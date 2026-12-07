package configsync

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"berthport/internal/config"
	"berthport/internal/parser"
	"berthport/internal/store"
)

type memoryStore struct {
	mu               sync.Mutex
	blobs            map[string][]byte
	conditional      bool
	failAfterPublish bool
}

func memory() *memoryStore { return &memoryStore{blobs: map[string][]byte{}, conditional: true} }
func (m *memoryStore) Read(_ context.Context, key string) ([]byte, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.blobs[key]
	if !ok {
		return nil, "", errMissing
	}
	return bytes.Clone(b), `"` + digest(b) + `"`, nil
}
func (m *memoryStore) Write(_ context.Context, key string, b []byte, rev string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.blobs[key]
	if m.conditional && ((ok && rev == "") || (rev != "" && rev != `"`+digest(old)+`"`)) {
		return errChanged
	}
	m.blobs[key] = bytes.Clone(b)
	if key == headKey && m.failAfterPublish {
		m.failAfterPublish = false
		return errors.New("lost response")
	}
	return nil
}
func (m *memoryStore) WriteUnconditional(_ context.Context, key string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.blobs[key] = bytes.Clone(b)
	if key == headKey && m.failAfterPublish {
		m.failAfterPublish = false
		return errors.New("lost response")
	}
	return nil
}
func (m *memoryStore) WriteNew(ctx context.Context, k string, b []byte) error {
	return m.Write(ctx, k, b, "")
}
func (m *memoryStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.blobs, key)
	return nil
}
func (m *memoryStore) List(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return keys(m.blobs), nil
}
func (m *memoryStore) Probe(context.Context) (bool, error) { return m.conditional, nil }
func davServer(t *testing.T, m *memoryStore) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "test" || p != "dav-secret" {
			w.WriteHeader(401)
			return
		}
		key := path.Base(r.URL.Path)
		ctx := r.Context()
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(405)
		case "GET":
			b, rev, e := m.Read(ctx, key)
			if e != nil {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("ETag", rev)
			w.Write(b)
		case "PUT":
			b, _ := io.ReadAll(r.Body)
			rev := r.Header.Get("If-Match")
			if e := m.Write(ctx, key, b, rev); e != nil {
				w.WriteHeader(412)
				return
			}
			w.WriteHeader(201)
		case "DELETE":
			m.Delete(ctx, key)
			w.WriteHeader(204)
		case "PROPFIND":
			if r.Header.Get("Depth") != "1" {
				t.Error("missing depth")
			}
			list, _ := m.List(ctx)
			w.WriteHeader(207)
			fmt.Fprint(w, `<d:multistatus xmlns:d="DAV:">`)
			for _, k := range list {
				fmt.Fprint(w, "<d:response><d:href>")
				xml.EscapeText(w, []byte(r.URL.Path+k))
				fmt.Fprint(w, "</d:href></d:response>")
			}
			fmt.Fprint(w, "</d:multistatus>")
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func device(t *testing.T, open func(Config) (Storage, error), url, name string) *Engine {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(&config.Config{DBType: config.DBSQLite, DBDSN: dir + "/test.db", DataDir: dir})
	must(t, err)
	sql, _ := db.DB()
	t.Cleanup(func() { sql.Close() })
	e := New(db, nil)
	e.storage = open
	c := Config{Provider: "webdav", URL: url, Directory: "space", User: "test", Password: "dav-secret", Passphrase: "backup secret", Device: name, Interval: 30, Mode: "merge"}
	_, err = e.Configure(t.Context(), c, false)
	must(t, err)
	return e
}
func commitPlan(t *testing.T, e *Engine, req Request) Plan {
	t.Helper()
	p, err := e.Run(t.Context(), req)
	must(t, err)
	req.Token = p.Token
	p, err = e.Run(t.Context(), req)
	must(t, err)
	if !p.Applied {
		t.Fatalf("not applied: %+v", p)
	}
	return p
}
func group(t *testing.T, e *Engine) store.ProxyGroup {
	t.Helper()
	var g store.ProxyGroup
	must(t, e.db.First(&g).Error)
	return g
}
func TestStorageContract(t *testing.T) {
	for _, provider := range []string{"memory", "webdav"} {
		t.Run(provider, func(t *testing.T) {
			m := memory()
			open := func(Config) (Storage, error) { return m, nil }
			url := "https://example.test"
			if provider == "webdav" {
				url = davServer(t, m)
				open = newDAV
			}
			a := device(t, open, url, "A")
			b := device(t, open, url, "B")
			must(t, a.db.Create(&store.ProxyGroup{Name: "Group", Strategy: "select"}).Error)
			v, err := a.Backup(t.Context())
			must(t, err)
			if _, _, err = m.Read(t.Context(), headKey); !errors.Is(err, errMissing) {
				t.Fatal("backup published a head")
			}
			versions, err := b.History(t.Context(), false)
			must(t, err)
			if len(versions) != 1 || versions[0].ID != v.ID {
				t.Fatal(versions)
			}
			commitPlan(t, b, Request{Mode: "restore", Version: v.ID})
			commitPlan(t, a, Request{Mode: "merge"})
			commitPlan(t, b, Request{Mode: "merge"})
			ga, gb := group(t, a), group(t, b)
			if ga.SyncID != gb.SyncID {
				t.Fatal("IDs not paired")
			}
			must(t, a.db.Model(&ga).Updates(map[string]any{"name": "A one", "interval_sec": 60}).Error)
			must(t, b.db.Model(&gb).Updates(map[string]any{"name": "B one", "interval_sec": 90}).Error)
			commitPlan(t, b, Request{Mode: "merge"})
			p, err := a.Run(t.Context(), Request{Mode: "merge"})
			must(t, err)
			if len(p.Conflicts) != 2 {
				t.Fatalf("conflicts: %+v", p)
			}
			choices := map[string]string{}
			for _, c := range p.Conflicts {
				choices[c.ID] = "local"
				if c.Field == "interval_sec" {
					choices[c.ID] = "remote"
				}
			}
			must(t, b.db.Model(&gb).Update("name", "B two").Error)
			commitPlan(t, b, Request{Mode: "push"})
			req := Request{Mode: "merge", Token: p.Token, Choices: choices}
			fresh, err := a.Run(t.Context(), req)
			must(t, err)
			if !fresh.Stale || fresh.Applied {
				t.Fatal("stale submission applied")
			}
			for _, c := range fresh.Conflicts {
				if c.Field == "name" {
					if choices[c.ID] != "" || c.Remote != "B two" {
						t.Fatal(c)
					}
					choices[c.ID] = "local"
				} else if choices[c.ID] != "remote" {
					t.Fatal("unchanged choice lost")
				}
			}
			req.Token = fresh.Token
			done, err := a.Run(t.Context(), req)
			must(t, err)
			if !done.Applied {
				t.Fatal(done)
			}
			got := group(t, a)
			if got.Name != "A one" || got.IntervalSec != 90 {
				t.Fatal(got)
			}
			commitPlan(t, b, Request{Mode: "pull"})
			if group(t, b).Name != "A one" {
				t.Fatal("wrong convergence")
			}
			_, rev, _ := m.Read(t.Context(), headKey)
			commitPlan(t, b, Request{Mode: "merge"})
			cipher, rev2, _ := m.Read(t.Context(), headKey)
			if rev2 != rev || bytes.Contains(cipher, []byte("A one")) {
				t.Fatal("no-op wrote new head or plaintext leaked")
			}
		})
	}
}
func TestRestoreReferencesAndLocalFields(t *testing.T) {
	m := memory()
	open := func(Config) (Storage, error) { return m, nil }
	a := device(t, open, "https://example.test", "A")
	b := device(t, open, "https://example.test", "B")
	tag := store.Tag{Name: "T"}
	must(t, a.db.Create(&tag).Error)
	sub := store.Subscription{Name: "Feed", URL: "https://example.test/auth", TagID: &tag.ID}
	must(t, a.db.Create(&sub).Error)
	n := store.Node{Name: "renamed", OriginalName: "up", Source: "subscription", SubscriptionID: &sub.ID, Protocol: "http", Port: 80, Server: "a", Config: []byte(`{}`), Fingerprint: parser.Fingerprint(&parser.Proxy{Protocol: "http", Port: 80, Server: "a"})}
	must(t, a.db.Create(&n).Error)
	must(t, a.db.Create(&store.NodeTag{NodeID: n.ID, TagID: tag.ID}).Error)
	g := store.ProxyGroup{Name: "G", Strategy: "select", SelectedNodeID: &n.ID, AutoRule: []byte(fmt.Sprintf(`{"match":"all","tag_ids":[%d],"subscription_ids":[%d]}`, tag.ID, sub.ID))}
	must(t, a.db.Create(&g).Error)
	must(t, a.db.Create(&store.GroupMember{GroupID: g.ID, NodeID: n.ID, Sort: 2}).Error)
	must(t, a.db.Create(&store.PortBinding{Port: 14567, TargetType: "group", TargetID: g.ID, AuthUser: "a", AuthPass: "secret"}).Error)
	must(t, a.db.Model(&n).Update("enabled", false).Error)
	must(t, b.db.Create(&store.Tag{Name: "existing"}).Error)
	must(t, b.db.Create(&store.Setting{Key: "core.singbox_path", Value: `"/machine/b"`}).Error)
	must(t, a.db.Create(&store.Setting{Key: "port.range", Value: `[21000,22000]`}).Error)
	v, err := a.Backup(t.Context())
	must(t, err)
	commitPlan(t, b, Request{Mode: "restore", Version: v.ID})
	la, err := a.readLocal(nil)
	must(t, err)
	lb, err := b.readLocal(nil)
	must(t, err)
	if digest(la) != digest(lb) {
		t.Fatal("relationships changed")
	}
	var local store.Setting
	must(t, b.db.First(&local).Error)
	if local.Value != `"/machine/b"` {
		t.Fatal(local)
	}
	var portRange store.Setting
	must(t, b.db.Where("name = ?", "port.range").First(&portRange).Error)
	if portRange.Value != `[21000,22000]` {
		t.Fatal(portRange)
	}
	versions, err := b.History(t.Context(), false)
	must(t, err)
	idx := slices.IndexFunc(versions, func(v Version) bool { return v.Kind == "local" })
	if idx < 0 {
		t.Fatal("missing recovery point")
	}
	commitPlan(t, b, Request{Mode: "restore", Version: versions[idx].ID})
	after, _ := b.readLocal(nil)
	if len(after) != 1 {
		t.Fatal(after)
	}
}

func TestAutomaticInitializesNewSpace(t *testing.T) {
	m := memory()
	e := device(t, func(Config) (Storage, error) { return m, nil }, "https://example.test", "A")
	must(t, e.db.Create(&store.ProxyGroup{Name: "Group", Strategy: "select"}).Error)
	c, err := e.config()
	must(t, err)
	c.Conditional = false
	must(t, save(e.db, "config", c))
	c.Auto = true
	info, err := e.Configure(t.Context(), c, false)
	must(t, err)
	if !info.Config.Auto || info.Status.Initialized {
		t.Fatalf("unexpected initial automatic state: %+v", info)
	}
	info.Status.Next = time.Now().Add(-time.Minute)
	must(t, save(e.db, statusKey(c), info.Status))
	e.scheduled(t.Context())
	info, err = e.Info()
	must(t, err)
	if !info.Status.Initialized || info.Status.Error != "" {
		t.Fatalf("automatic initialization failed: %+v", info.Status)
	}
}

func TestAutomaticAndInterruptedPublication(t *testing.T) {
	m := memory()
	open := func(Config) (Storage, error) { return m, nil }
	e := device(t, open, "https://example.test", "A")
	g := store.ProxyGroup{Name: "A", Strategy: "select"}
	must(t, e.db.Create(&g).Error)
	commitPlan(t, e, Request{Mode: "merge"})
	c, err := e.config()
	must(t, err)
	c.Auto = true
	_, err = e.Configure(t.Context(), c, false)
	must(t, err)
	must(t, e.db.Model(&g).Update("name", "B").Error)
	m.failAfterPublish = true
	var st state
	must(t, e.readState(c, &st))
	st.Status.Next = time.Now().Add(-time.Minute)
	must(t, save(e.db, statusKey(c), st.Status))
	e.scheduled(t.Context())
	info, err := e.Info()
	must(t, err)
	if info.Status.Error == "" {
		t.Fatal("incomplete write should be recorded")
	}
	must(t, e.db.Model(&g).Update("name", "C").Error)
	commitPlan(t, e, Request{Mode: "merge"})
	if group(t, e).Name != "C" {
		t.Fatal("lost concurrent edit")
	}
	data, _, _ := m.Read(t.Context(), headKey)
	if _, err = openArchive(data, "wrong"); err == nil {
		t.Fatal("wrong password accepted")
	}
	data[len(data)-1] ^= 1
	if _, err = openArchive(data, c.Passphrase); err == nil {
		t.Fatal("tampered file accepted")
	}
}
func TestLimitedStorage(t *testing.T) {
	m := memory()
	m.conditional = false
	url := davServer(t, m)
	e := device(t, newDAV, url, "A")
	info, err := e.Info()
	must(t, err)
	if info.Config.Conditional || info.Config.Passphrase != "" || info.Config.Password != "" {
		t.Fatal("bad public config")
	}
	commitPlan(t, e, Request{Mode: "merge"})
	v, err := e.Backup(t.Context())
	must(t, err)
	if !strings.HasPrefix(v.ID, "manual_") {
		t.Fatal(v)
	}
	commitPlan(t, e, Request{Mode: "restore", Version: v.ID})
}

func TestAutoConflictAndModes(t *testing.T) {
	m := memory()
	open := func(Config) (Storage, error) { return m, nil }
	a := device(t, open, "https://example.test", "A")
	b := device(t, open, "https://example.test", "B")
	tag := store.Tag{Name: "shared", Color: "red"}
	must(t, a.db.Create(&tag).Error)
	commitPlan(t, a, Request{Mode: "merge"})
	commitPlan(t, b, Request{Mode: "merge"})
	ca, _ := a.config()
	ca.Auto = true
	_, err := a.Configure(t.Context(), ca, false)
	must(t, err)
	runDue := func(e *Engine) {
		t.Helper()
		c, _ := e.config()
		info, _ := e.Info()
		info.Status.Next = time.Now().Add(-time.Minute)
		must(t, save(e.db, statusKey(c), info.Status))
		e.scheduled(t.Context())
	}
	must(t, a.db.Model(&tag).Update("color", "blue").Error)
	must(t, b.db.Model(&store.Tag{}).Where("name = ?", "shared").Update("color", "green").Error)
	commitPlan(t, b, Request{Mode: "push"})
	_, rev, _ := m.Read(t.Context(), headKey)
	runDue(a)
	info, _ := a.Info()
	if info.Status.Conflicts != 1 || info.Status.Next.Before(time.Now()) {
		t.Fatal(info.Status)
	}
	runDue(a)
	again, _ := a.Info()
	_, rev2, _ := m.Read(t.Context(), headKey)
	if info.Status.Notice != again.Status.Notice || rev != rev2 {
		t.Fatal("repeated task overwrote conflict")
	}
	reopened := New(a.db, nil)
	reopened.storage = open
	info, _ = reopened.Info()
	if info.Status.Conflicts != 1 {
		t.Fatal("lost pending conflict")
	}
	p, err := reopened.Run(t.Context(), Request{Mode: "merge"})
	must(t, err)
	choice := map[string]string{p.Conflicts[0].ID: "remote"}
	must(t, a.db.Model(&tag).Update("color", "yellow").Error)
	p, err = reopened.Run(t.Context(), Request{Mode: "merge", Token: p.Token, Choices: choice})
	must(t, err)
	if !p.Stale || p.Applied || p.Conflicts[0].Local != "yellow" {
		t.Fatal("stale local edit accepted")
	}
	ca.Mode = "pull"
	_, err = a.Configure(t.Context(), ca, false)
	must(t, err)
	runDue(a)
	var result store.Tag
	must(t, a.db.First(&result).Error)
	if result.Color != "green" {
		t.Fatal(result)
	}
	ca.Mode = "push"
	_, err = a.Configure(t.Context(), ca, false)
	must(t, err)
	must(t, a.db.Model(&tag).Update("color", "pink").Error)
	runDue(a)
	commitPlan(t, b, Request{Mode: "pull"})
	must(t, b.db.First(&result).Error)
	if result.Color != "pink" {
		t.Fatal(result)
	}
	v, err := a.Backup(t.Context())
	must(t, err)
	commitPlan(t, a, Request{Mode: "restore", Version: v.ID})
	info, _ = a.Info()
	if info.Config.Auto || !info.Status.Next.IsZero() {
		t.Fatal("restore left automation running")
	}
	ca.URL = "https://second.test"
	info, err = a.Configure(t.Context(), ca, false)
	must(t, err)
	if info.Config.Auto || info.Status.Initialized || info.Status.Conflicts != 0 {
		t.Fatal("authorization or baseline leaked across spaces")
	}
}
func TestReferenceAndFieldChoicesCompose(t *testing.T) {
	m := memory()
	open := func(Config) (Storage, error) { return m, nil }
	a := device(t, open, "https://example.test", "A")
	b := device(t, open, "https://example.test", "B")
	tag := store.Tag{Name: "T"}
	must(t, a.db.Create(&tag).Error)
	g := store.ProxyGroup{Name: "G", Strategy: "select"}
	must(t, a.db.Create(&g).Error)
	commitPlan(t, a, Request{Mode: "merge"})
	commitPlan(t, b, Request{Mode: "merge"})
	must(t, a.db.Delete(&tag).Error)
	must(t, a.db.Model(&g).Update("test_url", "https://local.test").Error)
	gb := group(t, b)
	var tb store.Tag
	must(t, b.db.First(&tb).Error)
	must(t, b.db.Model(&gb).Update("auto_rule", []byte(fmt.Sprintf(`{"match":"any","tag_ids":[%d]}`, tb.ID))).Error)
	commitPlan(t, b, Request{Mode: "push"})
	p, err := a.Run(t.Context(), Request{Mode: "merge"})
	must(t, err)
	if len(p.Conflicts) != 1 {
		t.Fatal(p)
	}
	p, err = a.Run(t.Context(), Request{Mode: "merge", Token: p.Token, Choices: map[string]string{p.Conflicts[0].ID: "remote"}})
	must(t, err)
	if !p.Applied || group(t, a).TestURL != "https://local.test" {
		t.Fatalf("reference choice overwrote unrelated field: %+v", p)
	}
}
func TestRetentionAndScope(t *testing.T) {
	m := memory()
	open := func(Config) (Storage, error) { return m, nil }
	a := device(t, open, "https://example.test", "A")
	b := device(t, open, "https://example.test", "B")
	c, _ := a.config()
	c.Scope = []string{"theme"}
	_, err := a.Configure(t.Context(), c, false)
	must(t, err)
	must(t, a.db.Create(&store.Setting{Key: "ui.theme", Value: `{"name":"dark","mode":"dark"}`}).Error)
	commitPlan(t, a, Request{Mode: "merge"})
	tag := store.Tag{Name: "only b"}
	must(t, b.db.Create(&tag).Error)
	commitPlan(t, b, Request{Mode: "merge"})
	head, _, err := readVersion(t.Context(), a.db, c, m, "")
	must(t, err)
	if head.Rows["pref/ui.theme"] == nil {
		t.Fatal("unselected remote preference lost")
	}
	var count int64
	must(t, b.db.Model(&store.Setting{}).Where("name = ?", "ui.theme").Count(&count).Error)
	if count != 0 {
		t.Fatal("unselected preference restored")
	}
	for i := 0; i < 32; i++ {
		v := newVersion("sync", "A")
		m.blobs[v.ID] = []byte("old")
		v = newVersion("local", "A")
		must(t, save(a.db, recoveryPrefix(c)+v.ID, []byte("local")))
	}
	v, err := a.Backup(t.Context())
	must(t, err)
	must(t, a.prune(t.Context(), c, m, true))
	vs, err := a.History(t.Context(), false)
	must(t, err)
	counts := map[string]int{}
	for _, v := range vs {
		counts[v.Kind]++
	}
	if counts["sync"] != 30 || counts["local"] != 30 || counts["manual"] != 1 {
		t.Fatal(counts)
	}
	must(t, a.DeleteBackup(t.Context(), v.ID))
}

// raceStorage models a third device publishing after GET but just before our PUT.
type raceStorage struct {
	Storage
	beforeWrite func()
}

func (s *raceStorage) Write(ctx context.Context, key string, data []byte, expected string) error {
	if key == headKey && s.beforeWrite != nil {
		write := s.beforeWrite
		s.beforeWrite = nil
		write()
	}
	return s.Storage.Write(ctx, key, data, expected)
}
func TestRaceAfterConfirmation(t *testing.T) {
	m := memory()
	race := &raceStorage{Storage: m}
	a := device(t, func(Config) (Storage, error) { return race, nil }, "https://example.test", "A")
	tag := store.Tag{Name: "name", Color: "red"}
	must(t, a.db.Create(&tag).Error)
	commitPlan(t, a, Request{Mode: "merge"})
	c, _ := a.config()
	h, revision, err := readVersion(t.Context(), a.db, c, m, "")
	must(t, err)
	for id, r := range h.Rows {
		if kind(id) == "pref" {
			continue
		}
		r["color"] = "remote"
	}
	h.Version = newVersion("sync", "B")
	encrypted, err := seal(h, c.Passphrase)
	must(t, err)
	must(t, a.db.Model(&tag).Update("color", "local").Error)
	p, err := a.Run(t.Context(), Request{Mode: "merge"})
	must(t, err)
	race.beforeWrite = func() { must(t, m.Write(t.Context(), headKey, encrypted, revision)) }
	p, err = a.Run(t.Context(), Request{Mode: "merge", Token: p.Token})
	must(t, err)
	if p.Applied || !p.Stale || len(p.Conflicts) != 1 {
		t.Fatal(p)
	}
	var got store.Tag
	must(t, a.db.First(&got).Error)
	if got.Color != "local" {
		t.Fatal(got)
	}
	h, _, err = readVersion(t.Context(), a.db, c, m, "")
	must(t, err)
	for id, r := range h.Rows {
		if kind(id) == "pref" {
			continue
		}
		if r["color"] != "remote" {
			t.Fatal("third device's update was overwritten")
		}
	}
}
func TestStableIDAdoptionAndSchema(t *testing.T) {
	m := memory()
	open := func(Config) (Storage, error) { return m, nil }
	a := device(t, open, "https://example.test", "A")
	b := device(t, open, "https://example.test", "B")
	ta := store.Tag{Name: "old"}
	must(t, a.db.Create(&ta).Error)
	_, err := a.readLocal(nil)
	must(t, err)
	must(t, a.db.Model(&ta).Update("name", "renamed").Error)
	tb := store.Tag{Name: "renamed"}
	must(t, b.db.Create(&tb).Error)
	commitPlan(t, a, Request{Mode: "merge"})
	commitPlan(t, b, Request{Mode: "merge"})
	var ra, rb store.Tag
	must(t, a.db.First(&ra).Error)
	must(t, b.db.First(&rb).Error)
	if rb.ID != tb.ID || rb.SyncID != ra.SyncID {
		t.Fatal("failed to preserve local numeric identity while pairing")
	}
	doc, err := b.readLocal(nil)
	must(t, err)
	doc[rb.SyncID]["id"] = float64(999)
	if validate(doc) == nil {
		t.Fatal("archive can inject local database IDs")
	}
}
