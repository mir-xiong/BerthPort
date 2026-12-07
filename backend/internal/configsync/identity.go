package configsync

import (
	"maps"
	"strings"

	"gorm.io/gorm"

	"berthport/internal/parser"
	"berthport/internal/store"
)

// An independently imported object can already have a different stable ID (for
// example, a node changed its credentials before its first sync with this space).
// Adopt the published ID only for unambiguous newcomers on both sides.
func initialAliases(local, remote, base snapshot) map[string]string {
	natural := func(id string, r record) string {
		switch kind(id) {
		case "node":
			return "node:" + parser.Fingerprint(asProxy(r))
		case "tag", "sub", "group":
			return kind(id) + ":" + text(r, "name")
		case "port":
			return "port:" + digest(r["port"])
		}
		return ""
	}
	index := map[string]string{}
	for id, r := range remote {
		if local[id] == nil && base[id] == nil {
			index[natural(id, r)] = id
		}
	}
	aliases := map[string]string{}
	for id, r := range local {
		if remote[id] != nil || base[id] != nil {
			continue
		}
		k := natural(id, r)
		if v := index[k]; k != "" && v != "" {
			aliases[id] = v
		}
	}
	return aliases
}
func rekey(s snapshot, aliases map[string]string) snapshot {
	if len(aliases) == 0 {
		return s
	}
	out := snapshot{}
	replace := func(v string) string {
		if id := aliases[v]; id != "" {
			return id
		}
		return v
	}
	for id, r := range s {
		copy := maps.Clone(r)
		for k, v := range r {
			switch k {
			case "target", "selected", "subscription", "tag":
				copy[k] = replace(text(r, k))
			default:
				if prefix, ref, ok := strings.Cut(k, ":"); ok && aliases[ref] != "" {
					delete(copy, k)
					copy[prefix+":"+aliases[ref]] = v
				}
			}
		}
		out[replace(id)] = copy
	}
	return out
}
func saveAliases(tx *gorm.DB, aliases map[string]string) error {
	tables := map[string]any{"tag": &store.Tag{}, "sub": &store.Subscription{}, "node": &store.Node{}, "port": &store.PortBinding{}, "group": &store.ProxyGroup{}}
	for old, id := range aliases {
		if err := tx.Model(tables[kind(old)]).Where("sync_id = ?", old).UpdateColumn("sync_id", id).Error; err != nil {
			return err
		}
	}
	return nil
}
