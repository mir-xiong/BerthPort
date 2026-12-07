package configsync

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

var errLocalChanged = errors.New("本机配置已变化，请重新比较")

const headKey = "berthport-latest.bp"

type Request struct {
	Reveal  bool              `json:"reveal"`
	Mode    string            `json:"mode"`
	Version string            `json:"version"`
	Token   string            `json:"token"`
	Choices map[string]string `json:"choices"`
}
type Plan struct {
	LocalTime   time.Time  `json:"local_time"`
	Token       string     `json:"token"`
	Conflicts   []Conflict `json:"conflicts"`
	Local       []Change   `json:"local"`
	Remote      []Change   `json:"remote"`
	LocalCount  int        `json:"local_count"`
	RemoteCount int        `json:"remote_count"`
	Version     Version    `json:"version"`
	Device      string     `json:"device"`
	Applied     bool       `json:"applied"`
	Stale       bool       `json:"stale"`
	Blocked     bool       `json:"blocked"`
}

func (e *Engine) connection() (Config, Storage, error) {
	c, err := e.config()
	if err != nil {
		return c, nil, err
	}
	if c.URL == "" {
		return c, nil, errors.New("请先配置存储连接")
	}
	s, err := e.storage(c)
	return c, s, err
}
func (e *Engine) readLocal(scope []string) (snapshot, error) {
	var l *localData
	err := e.db.Transaction(func(tx *gorm.DB) error {
		var err error
		l, err = capture(tx, scope)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return nil, err
	}
	return l.rows, nil
}
func readVersionBlob(ctx context.Context, db *gorm.DB, c Config, s Storage, version string) (archive, string, []byte, error) {
	var b []byte
	var rev string
	var err error
	if version == "" {
		b, rev, err = s.Read(ctx, headKey)
	} else {
		v, ok := parseVersion(version)
		if !ok {
			return archive{}, "", nil, errors.New("无效的备份版本")
		}
		if v.Kind == "local" {
			err = load(db, recoveryPrefix(c)+version, &b)
			if err == nil && len(b) == 0 {
				err = errMissing
			}
		} else {
			b, _, err = s.Read(ctx, version)
		}
	}
	if err != nil {
		return archive{}, "", b, err
	}
	a, err := openArchive(b, c.Passphrase)
	if err == nil && version != "" && version != a.Version.ID {
		err = errors.New("版本与备份文件不匹配")
	}
	return a, rev, b, err
}
func readVersion(ctx context.Context, db *gorm.DB, c Config, s Storage, version string) (archive, string, error) {
	a, rev, _, err := readVersionBlob(ctx, db, c, s, version)
	return a, rev, err
}
func (e *Engine) Run(ctx context.Context, req Request) (Plan, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, err := e.run(ctx, req, false)
	if errors.Is(err, errChanged) || errors.Is(err, errLocalChanged) {
		req.Token = ""
		p, err = e.run(ctx, req, false)
		p.Stale = true
	}
	return p, err
}
func (e *Engine) run(ctx context.Context, req Request, auto bool) (p Plan, err error) {
	c, s, err := e.connection()
	if err != nil {
		return p, err
	}
	if !modes(req.Mode) && req.Mode != "restore" {
		return p, errors.New("未知同步操作")
	}
	restore := req.Mode == "restore"
	if restore != (req.Version != "") {
		return p, errors.New("恢复时须指定历史版本")
	}
	var st state
	if err = e.readState(c, &st); err != nil {
		return p, err
	}
	now := time.Now()
	st.Status.LastAttempt = now
	if auto {
		st.Status.Next = now.Add(time.Duration(c.Interval) * time.Minute)
	}
	defer func() {
		if err != nil {
			st.Status.Error = err.Error()
		}
		if !p.Applied {
			if se := save(e.db, statusKey(c), st.Status); err == nil && se != nil {
				err = se
			}
		}
	}()
	a, rev, initialBlob, err := readVersionBlob(ctx, e.db, c, s, req.Version)
	missing := errors.Is(err, errMissing)
	if missing && !restore && req.Mode != "pull" && (st.Base == nil || (req.Mode == "push" && !auto)) {
		a.Rows = snapshot{}
		err = nil
	}
	if err != nil {
		if missing && !restore && st.Base == nil && req.Mode == "pull" {
			return p, errors.New("远端尚无同步版本，请选择合并同步或用本机覆盖远端完成首次初始化")
		}
		if missing && !restore && st.Base != nil {
			return p, errors.New("远端最新版本已丢失，请检查存储目录，或手动预览「用本机覆盖远端」重新初始化")
		}
		return p, err
	}
	if !restore && !missing && rev == "" && c.Conditional {
		return p, errors.New("存储无法校验远端版本，请重新测试连接")
	}
	scope := syncScope(c.Scope)
	if restore || req.Mode == "pull" {
		scope = nil
		for _, v := range syncScope(c.Scope) {
			if slices.Contains(a.Scope, v) {
				scope = append(scope, v)
			}
		}
	}
	local, err := e.readLocal(scope)
	if err != nil {
		return p, err
	}
	remote := scoped(a.Rows, scope)
	base := scoped(st.Base, scope)
	uncertain := false
	if st.Pending != nil && !restore {
		published := a.Version.ID == st.Pending.Version
		if !published && !missing {
			_, _, check := s.Read(ctx, st.Pending.Version)
			if check != nil && !errors.Is(check, errMissing) {
				return p, check
			}
			published = check == nil
		}
		if published {
			base = scoped(st.Pending.Before, scope)
		} else if !missing && a.Version.ID != st.Pending.Parent { // The published history may have expired while this device was offline.
			uncertain = true
		}
	}
	original := local
	aliases := initialAliases(local, remote, base)
	local = rekey(local, aliases)
	p.LocalTime = now
	p.Device = c.Device
	p.Version = a.Version
	p.LocalCount = len(local)
	p.RemoteCount = len(remote)
	p.Token = digest([]any{space(c), scope, req.Mode, req.Version, original, base, remote, rev, uncertain})
	p.Stale = req.Token != "" && req.Token != p.Token
	var target snapshot
	switch req.Mode {
	case "merge":
		target, p.Conflicts, p.Blocked = merge(base, local, remote, req.Choices, req.Reveal, uncertain)
	case "pull", "restore":
		target = remote
	case "push":
		target = local
	}
	p.Local = changes(local, target)
	if !restore {
		p.Remote = changes(remote, target)
	}
	st.Status.Error = ""
	if req.Mode == "merge" {
		if len(p.Conflicts) > 0 {
			st.Status.Conflicts = len(p.Conflicts)
			st.Status.Notice = digest(p.Conflicts)
		} else {
			st.Status.Conflicts = 0
			st.Status.Notice = ""
		}
	}
	if p.Blocked || p.Stale || (!auto && req.Token == "") {
		return p, nil
	}
	if err = validate(target); err != nil {
		return p, err
	}
	publish := !restore && (len(p.Remote) > 0 || missing || (req.Mode != "pull" && slices.ContainsFunc(scope, func(v string) bool { return !slices.Contains(a.Scope, v) })))
	priorPending := st.Pending
	var payload []byte
	var next Version
	if publish {
		next = newVersion("sync", c.Device)
		// Keep remote preferences this device has not opted into. A pull only
		// applies categories previously published by a participating device.
		published := maps.Clone(target)
		for id, r := range a.Rows {
			if kind(id) == "pref" && !includesScope(scope, preferenceKeys[strings.TrimPrefix(id, "pref/")]) {
				published[id] = r
			}
		}
		categories := append(slices.Clone(a.Scope), scope...)
		slices.Sort(categories)
		payload, err = seal(archive{1, next, slices.Compact(categories), published}, c.Passphrase)
		if err != nil {
			return p, err
		}
		if !missing {
			if err = archivePrevious(ctx, c, s, a); err != nil {
				return p, err
			}
		}
		st.Pending = &publication{Parent: a.Version.ID, Version: next.ID, Before: local}
		if err = save(e.db, stateKey(c), st); err != nil {
			return p, err
		}
	}
	var checkpoint Version
	var backup []byte
	if len(p.Local) > 0 {
		checkpoint = newVersion("local", c.Device)
		backup, err = seal(archive{1, checkpoint, scope, local}, c.Passphrase)
		if err != nil {
			return p, err
		}
	}
	updated := st
	updated.Status.LastSuccess = now
	updated.Status.Conflicts = 0
	updated.Status.Notice = ""
	updated.Pending = nil
	if len(backup) > 0 {
		updated.Status.LocalRevision = randomID()
	}
	if !restore {
		updated.Status.Initialized = true
		updated.Base = target
	} else {
		c.Auto = false
		updated.Status.Next = time.Time{}
	}
	err = e.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		before, err := capture(tx, scope)
		if err != nil {
			return err
		}
		if digest(before.rows) != digest(original) {
			return errLocalChanged
		}
		if len(aliases) > 0 {
			if err = saveAliases(tx, aliases); err != nil {
				return err
			}
			before, err = capture(tx, scope)
			if err != nil {
				return err
			}
		}
		if len(backup) > 0 {
			if err = save(tx, recoveryPrefix(c)+checkpoint.ID, backup); err != nil {
				return err
			}
			if err = before.apply(tx, target, scope); err != nil {
				return err
			}
			after, err := capture(tx, scope)
			if err != nil {
				return err
			}
			if digest(after.rows) != digest(target) {
				return errors.New("恢复后的配置与预览不符，已回滚")
			}
		}
		if publish {
			if c.Conditional {
				err = s.Write(ctx, headKey, payload, rev)
			} else {
				current, _, readErr := s.Read(ctx, headKey)
				if errors.Is(readErr, errMissing) {
					current = nil
				} else if readErr != nil {
					err = readErr
				} else if !bytes.Equal(current, initialBlob) {
					err = errChanged
				}
				if err == nil {
					err = s.WriteUnconditional(ctx, headKey, payload)
				}
			}
			if err != nil {
				return err
			}
		} else if !restore {
			current, check, readErr := s.Read(ctx, headKey)
			if errors.Is(readErr, errMissing) {
				current = nil
			} else if readErr != nil {
				return readErr
			}
			if (c.Conditional && check != rev) || (!c.Conditional && !bytes.Equal(current, initialBlob)) {
				return errChanged
			}
		}
		if restore {
			if err = save(tx, "config", c); err != nil {
				return err
			}
		}
		if err := save(tx, statusKey(c), updated.Status); err != nil {
			return err
		}
		return save(tx, stateKey(c), updated)
	}, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		if publish && (errors.Is(err, errChanged) || errors.Is(err, errLocalChanged)) {
			st.Pending = priorPending
			if e2 := save(e.db, stateKey(c), st); e2 != nil {
				return p, e2
			}
		}
		return p, err
	}
	p.Applied = true
	if len(backup) > 0 && e.changed != nil {
		e.changed()
	}
	if publish || len(backup) > 0 {
		if err = e.prune(ctx, c, s, publish); err != nil {
			updated.Status.Error = "同步已完成，历史清理失败：" + err.Error()
			err = save(e.db, statusKey(c), updated.Status)
		}
	}
	return p, err
}
