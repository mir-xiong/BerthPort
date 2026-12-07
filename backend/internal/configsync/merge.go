package configsync

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"berthport/internal/parser"
)

type Conflict struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Object string `json:"object"`
	Field  string `json:"field"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	Reason string `json:"reason"`
}
type Change struct {
	Object string `json:"object"`
	Action string `json:"action"`
	LAN    bool   `json:"lan"`
}

func label(id string, states ...snapshot) string {
	for _, s := range states {
		if r := s[id]; r != nil {
			n := text(r, "name")
			if kind(id) == "port" {
				n = fmt.Sprintf("%s (%d)", n, number(r, "port"))
			}
			if n != "" {
				return kindNames[kind(id)] + " · " + n
			}
		}
	}
	return id
}

var kindNames = map[string]string{"node": "节点", "group": "分组", "tag": "标签", "sub": "订阅", "port": "端口", "pref": "偏好"}

func changes(from, to snapshot) []Change {
	var out []Change
	for _, id := range union(from, to) {
		if reflect.DeepEqual(from[id], to[id]) {
			continue
		}
		action := "修改"
		if from[id] == nil {
			action = "新增"
		}
		if to[id] == nil {
			action = "删除"
		}
		out = append(out, Change{label(id, to, from), action, kind(id) == "port" && !reflect.DeepEqual(from[id]["listen_lan"], to[id]["listen_lan"])})
	}
	return out
}
func union[V any](ms ...map[string]V) []string {
	all := map[string]bool{}
	for _, m := range ms {
		for k := range m {
			all[k] = true
		}
	}
	return keys(all)
}

type absent struct{}

func entry(m record, k string) any {
	if v, ok := m[k]; ok {
		return v
	}
	return absent{}
}
func valueView(field string, v any, reveal bool) string {
	if _, ok := v.(absent); ok {
		return "已删除或未设置"
	}
	if reveal {
		b, _ := json.Marshal(v)
		return string(b)
	}
	if r, ok := v.(record); ok {
		if name := text(r, "name"); name != "" {
			return name
		}
		return "已设置"
	}
	switch field {
	case "name", "port", "color", "protocol", "strategy", "interval_sec", "tolerance_ms", "enabled", "udp", "sort", "listen_lan", "update_interval_min", "target", "subscription", "selected", "tag", "source", "status", "original_name", "lb_strategy", "match":
		return fmt.Sprint(v)
	}
	if _, ok := v.(bool); ok {
		return fmt.Sprint(v)
	}
	return "••••"
}

type merger struct {
	uncertain     bool
	reveal        bool
	local, remote snapshot
	choices       map[string]string
	conflicts     []Conflict
	pending       bool
}

func (m *merger) choose(key, id, field, reason, lv, rv string, identity any) string {
	token := digest([]any{field, reason, identity})
	m.conflicts = append(m.conflicts, Conflict{token, key, id, field, lv, rv, reason})
	c := m.choices[token]
	if c != "local" && c != "remote" {
		m.pending = true
		return "local"
	}
	return c
}
func (m *merger) field(id string, path []string, b, l, r any) any {
	switch {
	case reflect.DeepEqual(l, r):
		return l
	case !m.uncertain && reflect.DeepEqual(l, b):
		return r
	case !m.uncertain && reflect.DeepEqual(r, b):
		return l
	}
	lm, lok := l.(record)
	rm, rok := r.(record)
	bm, _ := b.(record)
	if lok && rok {
		out := record{}
		for _, k := range union(bm, lm, rm) {
			v := m.field(id, append(slices.Clone(path), k), entry(bm, k), entry(lm, k), entry(rm, k))
			if _, missing := v.(absent); !missing {
				out[k] = v
			}
		}
		return out
	}
	field := strings.Join(path, ".")
	if field == "" {
		field = "整个对象"
	}
	last := ""
	if len(path) == 1 {
		last = path[0]
	}
	lv, rv := valueView(last, l, m.reveal), valueView(last, r, m.reveal)
	if slices.Contains([]string{"target", "subscription", "selected", "tag"}, last) {
		if v, ok := l.(string); ok {
			lv = label(v, m.local)
		}
		if v, ok := r.(string); ok {
			rv = label(v, m.remote)
		}
	}
	// Include referenced identities and their contents in choices that change relationships.
	refs := []any{}
	for _, side := range []struct {
		value any
		rows  snapshot
	}{{l, m.local}, {r, m.remote}} {
		links := record{}
		for k, v := range side.rows[id] {
			if strings.Contains(k, ":") || k == "target" || k == "subscription" || k == "tag" || k == "selected" {
				links[k] = v
			}
		}
		refs = append(refs, links)
		if s, ok := side.value.(string); ok && side.rows[s] != nil {
			refs = append(refs, side.rows[s])
		}
		for _, k := range path {
			if _, s, ok := strings.Cut(k, ":"); ok && side.rows[s] != nil {
				refs = append(refs, side.rows[s])
			}
		}
	}
	identity := []any{path, b, l, r, fmt.Sprintf("%T/%T/%T", b, l, r), refs}
	if m.choose(digest([]any{id, path}), label(id, m.local, m.remote), field, "两端修改不一致", lv, rv, append(identity, id)) == "remote" {
		return r
	}
	return l
}
func merge(base, local, remote snapshot, choices map[string]string, reveal, uncertain bool) (snapshot, []Conflict, bool) {
	m := merger{local: local, remote: remote, choices: choices, reveal: reveal, uncertain: uncertain}
	out := snapshot{}
	for _, id := range union(base, local, remote) {
		get := func(s snapshot) any {
			if r, ok := s[id]; ok {
				return r
			}
			return absent{}
		}
		v := m.field(id, nil, get(base), get(local), get(remote))
		if row, ok := v.(record); ok {
			out[id] = row
		}
	}
	// A field-wise merge can introduce a dangling reference or violate uniqueness.
	// Resolve the implicated objects together so either side is a coherent choice.
	// On first contact identical display names alone cannot establish that
	// two different nodes are the same. Resolve only cross-device ambiguities.
	pendingNames := ambiguousNodes(base, local, remote)
	seen := map[string]bool{}
	for {
		issues := append(pendingNames, problems(out)...)
		pendingNames = nil
		if len(issues) == 0 {
			break
		}
		progressed := false
		for _, i := range issues {
			slices.Sort(i.objects)
			names := []string{}
			left, right := snapshot{}, snapshot{}
			for _, id := range i.objects {
				names = append(names, label(id, local, remote))
				if v := local[id]; v != nil {
					left[id] = v
				}
				if v := remote[id]; v != nil {
					right[id] = v
				}
			}
			sig := digest([]any{i.reason, i.owner, i.field, i.objects, left, right})
			if seen[sig] {
				continue
			}
			seen[sig] = true
			describe := func(s, full snapshot) string {
				var a []string
				for _, id := range i.objects {
					if s[id] == nil {
						a = append(a, "删除 "+label(id, local, remote))
						continue
					}
					v := label(id, s)
					if target := text(s[id], "target"); target != "" {
						v += " → " + label(target, full)
					}
					if kind(id) == "node" {
						v += " · " + text(s[id], "server")
					}
					a = append(a, v)
				}
				return strings.Join(a, "、")
			}
			choice := m.choose(digest([]any{i.objects, i.field, i.reason}), strings.Join(names, "、"), "对象与关联", i.reason, describe(left, local), describe(right, remote), sig)
			if m.choices[m.conflicts[len(m.conflicts)-1].ID] == "" {
				continue
			}
			side := left
			if choice == "remote" {
				side = right
			}
			if i.field != "" && side[i.owner] != nil && out[i.owner] != nil {
				// A dangling membership is one field of the owning object. Keep its other
				// independently merged fields (including any explicit user choices).
				row := maps.Clone(out[i.owner])
				if v, ok := side[i.owner][i.field]; ok {
					row[i.field] = v
				} else {
					delete(row, i.field)
				}
				out[i.owner] = row
				for _, id := range i.objects {
					if id != i.owner && out[id] == nil && side[id] != nil {
						out[id] = side[id]
					}
				}
			} else {
				for _, id := range i.objects {
					delete(out, id)
				}
				maps.Copy(out, side)
			}
			progressed = true
		}
		if m.pending || !progressed {
			break
		}
	}
	for id, r := range out {
		if kind(id) == "node" && text(r, "raw_uri") != "" {
			p := asProxy(r)
			p.Raw = text(r, "raw_uri")
			if parser.VerifiedRaw(p) == "" {
				clean := maps.Clone(r)
				clean["raw_uri"] = ""
				out[id] = clean
			}
		}
	}
	if !m.pending && len(problems(out)) > 0 {
		m.pending = true
	}

	return out, m.conflicts, m.pending
}

func ambiguousNodes(base, local, remote snapshot) []issue {
	left := map[string][]string{}
	right := map[string][]string{}
	for id, r := range local {
		if kind(id) == "node" && remote[id] == nil && base[id] == nil {
			n := text(r, "name")
			left[n] = append(left[n], id)
		}
	}
	for id, r := range remote {
		if kind(id) == "node" && local[id] == nil && base[id] == nil {
			n := text(r, "name")
			right[n] = append(right[n], id)
		}
	}
	var issues []issue
	for _, n := range keys(left) {
		if len(right[n]) > 0 {
			issues = append(issues, issue{reason: "同名节点的连接配置不同，请选择保留哪一端", objects: append(left[n], right[n]...)})
		}
	}
	return issues
}
