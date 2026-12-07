package configsync

import (
	"context"
	"errors"
	"slices"
	"strings"

	"berthport/internal/store"
)

func archivePrevious(ctx context.Context, c Config, s Storage, a archive) error {
	payload, err := seal(a, c.Passphrase)
	if err != nil {
		return err
	}
	err = s.Write(ctx, a.Version.ID, payload, "")
	if errors.Is(err, errChanged) {
		existing, _, e := s.Read(ctx, a.Version.ID)
		if e != nil {
			return e
		}
		old, e := openArchive(existing, c.Passphrase)
		if e != nil || digest(old) != digest(a) {
			return errors.New("历史版本内容不一致")
		}
		return nil
	}
	return err
}
func (e *Engine) Backup(ctx context.Context) (Version, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, s, err := e.connection()
	if err != nil {
		return Version{}, err
	}
	scope := syncScope(c.Scope)
	local, err := e.readLocal(scope)
	if err != nil {
		return Version{}, err
	}
	v := newVersion("manual", c.Device)
	data, err := seal(archive{1, v, scope, local}, c.Passphrase)
	if err == nil {
		err = s.WriteNew(ctx, v.ID, data)
	}
	return v, err
}
func (e *Engine) versions(ctx context.Context, c Config, s Storage, remote bool) ([]Version, error) {
	var names []string
	var err error
	if remote {
		names, err = s.List(ctx)
		if err != nil {
			return nil, err
		}
	}
	prefix := recoveryPrefix(c)
	var local []string
	if err = e.db.Model(&store.SyncEntry{}).Where("entry_key LIKE ?", prefix+"%").Pluck("entry_key", &local).Error; err != nil {
		return nil, err
	}
	out := []Version{}
	for _, name := range names {
		if v, ok := parseVersion(name); ok && v.Kind != "local" {
			out = append(out, v)
		}
	}
	for _, name := range local {
		if v, ok := parseVersion(strings.TrimPrefix(name, prefix)); ok {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b Version) int { return b.Date.Compare(a.Date) })
	return out, nil
}
func (e *Engine) History(ctx context.Context, localOnly bool) ([]Version, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, s, err := e.connection()
	if err != nil {
		return nil, err
	}
	return e.versions(ctx, c, s, !localOnly)
}
func (e *Engine) DeleteBackup(ctx context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, ok := parseVersion(id)
	if !ok || v.Kind != "manual" {
		return errors.New("仅可删除手动备份")
	}
	_, s, err := e.connection()
	if err != nil {
		return err
	}
	return s.Delete(ctx, id)
}
func (e *Engine) prune(ctx context.Context, c Config, s Storage, remote bool) error {
	vs, err := e.versions(ctx, c, s, remote)
	if err != nil {
		return err
	}
	counts := map[string]int{}
	for _, v := range vs {
		counts[v.Kind]++
		if counts[v.Kind] <= 30 {
			continue
		}
		switch v.Kind {
		case "local":
			err = e.db.Where("entry_key = ?", recoveryPrefix(c)+v.ID).Delete(&store.SyncEntry{}).Error
		case "sync":
			if remote {
				err = s.Delete(ctx, v.ID)
				if errors.Is(err, errMissing) {
					err = nil
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
