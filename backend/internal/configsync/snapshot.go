// Package configsync synchronizes portable application configuration, independently of its storage provider.
package configsync

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"berthport/internal/store"
)

type record = map[string]any
type snapshot map[string]record

func digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func randomID() string                    { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func keys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
func text(r record, k string) string      { v, _ := r[k].(string); return v }
func kind(id string) string               { k, _, _ := strings.Cut(id, "/"); return k }
func object(v any) record                 { b, _ := json.Marshal(v); var r record; _ = json.Unmarshal(b, &r); return r }
func number(r record, k string) int       { n, _ := r[k].(float64); return int(n) }

// Only these model fields are portable. Relationship fields are added below after
// translating local IDs. New model fields must be opted into the archive format.
var portableFields = map[string][]string{
	"tag":   strings.Fields("name color"),
	"sub":   strings.Fields("name url user_agent update_interval_min enabled"),
	"node":  strings.Fields("name original_name protocol server port config source status enabled sort raw_uri"),
	"group": strings.Fields("name strategy test_url interval_sec tolerance_ms lb_strategy enabled sort"),
	"port":  strings.Fields("name port listen_lan auth_user auth_pass udp enabled"),
}

// Stable keys are initialized lazily for legacy rows. A shared natural key pairs
// independent imports on first contact; subsequent edits retain the saved identity.
func readRows[T any](tx *gorm.DB, typ string, rows *[]T, model func(*T) *store.Model, natural func(*T) string) (map[uint]string, error) {
	if err := tx.Order("id").Find(rows).Error; err != nil {
		return nil, err
	}
	ids := map[uint]string{}
	used := map[string]bool{}
	for i := range *rows {
		m := model(&(*rows)[i])
		if m.SyncID != "" {
			if used[m.SyncID] {
				return nil, errors.New("重复的同步标识")
			}
			used[m.SyncID] = true
		}
	}
	for i := range *rows {
		row := &(*rows)[i]
		m := model(row)
		if m.SyncID == "" {
			id := typ + "/" + digest(natural(row))[:32]
			if used[id] {
				id = typ + "/" + randomID()
			}
			if err := tx.Model(row).UpdateColumn("sync_id", id).Error; err != nil {
				return nil, err
			}
			m.SyncID = id
			used[id] = true
		}
		ids[m.ID] = m.SyncID
	}
	return ids, nil
}

type localData struct {
	rows   snapshot
	nodes  []store.Node
	tags   []store.Tag
	subs   []store.Subscription
	groups []store.ProxyGroup
	ports  []store.PortBinding
}

var preferenceKeys = map[string]string{"ui.theme": "theme", "test.url": "test", "test.timeout_ms": "test", "sub.default_ua": "subscription", "sub.default_interval_min": "subscription", "port.range": "port"}

const defaultPortRangeStart = 20000
const defaultPortRangeEnd = 29999

func syncScope(scope []string) []string {
	out := append(slices.Clone(scope), "port")
	slices.Sort(out)
	return slices.Compact(out)
}

func includesScope(scope []string, category string) bool {
	return slices.Contains(scope, category)
}

func capture(tx *gorm.DB, scope []string) (*localData, error) {
	l := &localData{rows: snapshot{}}
	tags, err := readRows(tx, "tag", &l.tags, func(v *store.Tag) *store.Model { return &v.Model }, func(v *store.Tag) string { return v.Name })
	if err != nil {
		return nil, err
	}
	subs, err := readRows(tx, "sub", &l.subs, func(v *store.Subscription) *store.Model { return &v.Model }, func(v *store.Subscription) string { return v.Name })
	if err != nil {
		return nil, err
	}
	nodes, err := readRows(tx, "node", &l.nodes, func(v *store.Node) *store.Model { return &v.Model }, func(v *store.Node) string { return v.Fingerprint })
	if err != nil {
		return nil, err
	}
	groups, err := readRows(tx, "group", &l.groups, func(v *store.ProxyGroup) *store.Model { return &v.Model }, func(v *store.ProxyGroup) string { return v.Name })
	if err != nil {
		return nil, err
	}
	_, err = readRows(tx, "port", &l.ports, func(v *store.PortBinding) *store.Model { return &v.Model }, func(v *store.PortBinding) string { return strconv.Itoa(v.Port) })
	if err != nil {
		return nil, err
	}
	add := func(id string, v any) record {
		full := object(v)
		r := record{}
		for _, k := range portableFields[kind(id)] {
			r[k] = full[k]
		}
		l.rows[id] = r
		return r
	}
	ref := func(index map[uint]string, id uint) string {
		v := index[id]
		if v == "" {
			err = fmt.Errorf("配置引用了不存在的对象 #%d", id)
		}
		return v
	}
	for _, t := range l.tags {
		add(t.SyncID, t)
	}
	for _, s := range l.subs {
		r := add(s.SyncID, s)
		if s.TagID != nil {
			r["tag"] = ref(tags, *s.TagID)
		}
	}
	for _, n := range l.nodes {
		r := add(n.SyncID, n)
		r["raw_uri"] = n.RawURI
		if n.SubscriptionID != nil {
			r["subscription"] = ref(subs, *n.SubscriptionID)
		}
	}
	for _, g := range l.groups {
		r := add(g.SyncID, g)
		if g.SelectedNodeID != nil {
			r["selected"] = ref(nodes, *g.SelectedNodeID)
		}
		var rule *store.GroupAutoRule
		if len(g.AutoRule) > 0 {
			if e := json.Unmarshal(g.AutoRule, &rule); e != nil {
				return nil, e
			}
		}
		if rule != nil {
			r["match"] = rule.Match
			r["name_regex"] = rule.NameRegex
			for _, id := range rule.TagIDs {
				r["rule:"+ref(tags, id)] = true
			}
			for _, id := range rule.SubscriptionIDs {
				r["rule:"+ref(subs, id)] = true
			}
		}
	}
	for _, p := range l.ports {
		r := add(p.SyncID, p)
		index := nodes
		if p.TargetType == store.TargetGroup {
			index = groups
		}
		r["target"] = ref(index, p.TargetID)
	}
	if err != nil {
		return nil, err
	}
	var links []store.NodeTag
	var members []store.GroupMember
	if err = tx.Find(&links).Error; err != nil {
		return nil, err
	}
	for _, v := range links {
		r := l.rows[nodes[v.NodeID]]
		if r == nil || tags[v.TagID] == "" {
			return nil, errors.New("无效的节点标签引用")
		}
		r["link:"+tags[v.TagID]] = true
	}
	if err = tx.Find(&members).Error; err != nil {
		return nil, err
	}
	for _, v := range members {
		r := l.rows[groups[v.GroupID]]
		if r == nil || nodes[v.NodeID] == "" {
			return nil, errors.New("无效的分组成员引用")
		}
		r["member:"+nodes[v.NodeID]] = float64(v.Sort)
	}
	var settings []store.Setting
	allowed := []string{}
	for k, category := range preferenceKeys {
		if includesScope(scope, category) {
			allowed = append(allowed, k)
		}
	}
	if len(allowed) > 0 {
		if err := tx.Where("name IN ?", allowed).Find(&settings).Error; err != nil {
			return nil, err
		}
		foundPortRange := false
		for _, s := range settings {
			var v any
			if err := json.Unmarshal([]byte(s.Value), &v); err != nil {
				return nil, err
			}
			l.rows["pref/"+s.Key] = record{"value": v}
			if s.Key == "port.range" {
				foundPortRange = true
			}
		}
		if !foundPortRange {
			l.rows["pref/port.range"] = record{"value": []any{float64(defaultPortRangeStart), float64(defaultPortRangeEnd)}}
		}
	}
	return l, nil
}
