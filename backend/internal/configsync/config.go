package configsync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"berthport/internal/store"
)

type Config struct {
	Provider    string   `json:"provider"`
	URL         string   `json:"url"`
	Directory   string   `json:"directory"`
	User        string   `json:"user"`
	Password    string   `json:"password,omitempty"`
	Passphrase  string   `json:"passphrase,omitempty"`
	Device      string   `json:"device"`
	Auto        bool     `json:"auto"`
	Interval    int      `json:"interval"`
	Mode        string   `json:"mode"`
	Scope       []string `json:"scope"`
	Conditional bool     `json:"conditional"`
}
type Status struct {
	Initialized   bool      `json:"initialized"`
	LocalRevision string    `json:"local_revision"`
	LastAttempt   time.Time `json:"last_attempt"`
	LastSuccess   time.Time `json:"last_success"`
	Next          time.Time `json:"next"`
	Error         string    `json:"error"`
	Conflicts     int       `json:"conflicts"`
	Notice        string    `json:"notice"`
}
type state struct {
	Base    snapshot     `json:"base"`
	Pending *publication `json:"pending,omitempty"`
	Status  Status       `json:"-"`
}
type publication struct {
	Parent  string
	Version string
	Before  snapshot
}
type Info struct {
	Config     Config `json:"config"`
	Status     Status `json:"status"`
	Configured bool   `json:"configured"`
}
type Engine struct {
	mu      sync.Mutex
	db      *gorm.DB
	changed func()
	storage func(Config) (Storage, error)
}

func New(db *gorm.DB, changed func()) *Engine {
	return &Engine{db: db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}), changed: changed, storage: openStorage}
}
func load(db *gorm.DB, k string, v any) error {
	var row store.SyncEntry
	if err := db.Where("entry_key = ?", k).Limit(1).Find(&row).Error; err != nil {
		return err
	}
	if row.Key == "" {
		return nil
	}
	return json.Unmarshal(row.Value, v)
}
func save(db *gorm.DB, k string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&store.SyncEntry{Key: k, Value: b}).Error
}
func space(c Config) string     { return digest([]string{c.Provider, c.URL, c.Directory, c.User})[:24] }
func stateKey(c Config) string  { return "state:" + space(c) }
func statusKey(c Config) string { return "status:" + space(c) }
func (e *Engine) readState(c Config, st *state) error {
	if err := load(e.db, stateKey(c), st); err != nil {
		return err
	}
	return load(e.db, statusKey(c), &st.Status)
}
func recoveryPrefix(c Config) string { return "rp:" + space(c) + ":" }
func (e *Engine) config() (Config, error) {
	host, _ := os.Hostname()
	if host == "" || len(host) > 80 {
		host = "BerthPort"
	}
	c := Config{Provider: "webdav", Mode: "merge", Interval: 30, Device: host, Directory: "BerthPort"}
	err := load(e.db, "config", &c)
	return c, err
}
func (e *Engine) Info() (Info, error) {
	c, err := e.config()
	if err != nil {
		return Info{}, err
	}
	var st state
	err = load(e.db, statusKey(c), &st.Status)
	c.Password = ""
	c.Passphrase = ""
	return Info{c, st.Status, c.URL != ""}, err
}
func modes(m string) bool { return m == "merge" || m == "push" || m == "pull" }
func (e *Engine) Configure(ctx context.Context, c Config, test bool) (Info, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	old, err := e.config()
	if err != nil {
		return Info{}, err
	}
	c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
	c.Directory = strings.Trim(strings.TrimSpace(c.Directory), "/")
	c.Device = strings.TrimSpace(c.Device)
	if !modes(c.Mode) || c.Interval < 1 || c.Interval > 10080 || c.Device == "" || len(c.Device) > 80 {
		return Info{}, errors.New("请检查存储类型、设备名、同步模式和间隔（1–10080 分钟）")
	}
	slices.Sort(c.Scope)
	c.Scope = slices.Compact(c.Scope)
	for _, s := range c.Scope {
		if !slices.Contains([]string{"theme", "test", "subscription"}, s) {
			return Info{}, errors.New("无效的偏好范围")
		}
	}
	if len(c.Scope) == 0 {
		c.Scope = nil
	}
	sameSpace := space(c) == space(old)
	if sameSpace {
		if c.Password == "" {
			c.Password = old.Password
		}
		if c.Passphrase == "" {
			c.Passphrase = old.Passphrase
		}
	}
	if c.Passphrase == "" {
		return Info{}, errors.New("请输入备份口令，换机恢复时需要同一口令")
	}
	if old.URL != "" && sameSpace && old.Passphrase != c.Passphrase {
		return Info{}, errors.New("此空间已有备份口令，请使用原口令或新建目录")
	}
	c.Conditional = old.Conditional
	if test || !sameSpace || old.Password != c.Password || old.Passphrase != c.Passphrase || !old.Conditional {
		caps, err := e.testConnection(ctx, c)
		if err != nil {
			return Info{}, err
		}
		c.Conditional = caps
	}

	if !sameSpace {
		c.Auto = false
	}
	var st state
	if err = e.readState(c, &st); err != nil {
		return Info{}, err
	}
	if c.Auto {
		st.Status.Next = time.Now().Add(time.Duration(c.Interval) * time.Minute)
	} else {
		st.Status.Next = time.Time{}
	}
	if !test {
		err = e.db.Transaction(func(tx *gorm.DB) error {
			if err := save(tx, "config", c); err != nil {
				return err
			}
			return save(tx, statusKey(c), st.Status)
		})
	}
	c.Passphrase = ""
	c.Password = ""
	return Info{c, st.Status, true}, err
}

func (e *Engine) testConnection(ctx context.Context, c Config) (bool, error) {
	stg, err := e.storage(c)
	if err != nil {
		return false, err
	}
	c.Conditional, err = stg.Probe(ctx)
	if err != nil {
		return false, err
	}
	b, _, err := stg.Read(ctx, headKey)
	if errors.Is(err, errMissing) {
		list, le := stg.List(ctx)
		if le != nil {
			return false, le
		}
		err = nil
		for _, k := range list {
			v, ok := parseVersion(k)
			if ok && v.Kind != "local" {
				b, _, err = stg.Read(ctx, k)
				break
			}
		}
	}
	if err != nil {
		return false, err
	}
	if b != nil {
		if _, err = openArchive(b, c.Passphrase); err != nil {
			return false, err
		}
	}
	return c.Conditional, nil
}

func (e *Engine) Schedule(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			e.scheduled(ctx)
		}
	}
}
func (e *Engine) scheduled(ctx context.Context) {
	if !e.mu.TryLock() {
		return
	}
	defer e.mu.Unlock()
	c, err := e.config()
	if err != nil || !c.Auto {
		return
	}
	var st state
	if load(e.db, statusKey(c), &st.Status) != nil || time.Now().Before(st.Status.Next) {
		return
	}
	_, _ = e.run(ctx, Request{Mode: c.Mode}, true)
}
