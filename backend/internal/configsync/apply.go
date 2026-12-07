package configsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"berthport/internal/parser"
	"berthport/internal/store"
)

type issue struct {
	reason       string
	objects      []string
	owner, field string
}

var objectID = regexp.MustCompile(`^(node|tag|sub|group|port)/[a-f0-9]{32}$`)

func asProxy(r record) *parser.Proxy {
	cfg, _ := r["config"].(map[string]any)
	return &parser.Proxy{Name: text(r, "name"), Protocol: text(r, "protocol"), Server: text(r, "server"), Port: number(r, "port"), Config: cfg}
}

// Validate the serialized shape before converting into a database model. In
// particular an imported document cannot supply local IDs or device settings.
func validShape(typ string, r record) bool {
	if r == nil {
		return false
	}
	if typ == "pref" {
		_, ok := r["value"]
		return ok && len(r) == 1
	}
	for _, field := range portableFields[typ] {
		if _, present := r[field]; !present {
			return false
		}
	}
	for k, v := range r {
		prefix, _, link := strings.Cut(k, ":")
		if link {
			switch {
			case typ == "node" && prefix == "link", typ == "group" && prefix == "rule":
				if v != true {
					return false
				}
			case typ == "group" && prefix == "member":
				if !integer(v) {
					return false
				}
			default:
				return false
			}
			continue
		}
		if !slices.Contains(portableFields[typ], k) {
			allowed := typ == "node" && k == "subscription" || typ == "port" && k == "target" || typ == "sub" && k == "tag" || typ == "group" && slices.Contains([]string{"match", "name_regex", "selected"}, k)
			if !allowed {
				return false
			}
		}
		switch k {
		case "enabled", "udp":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "listen_lan":
			if _, ok := v.(bool); v != nil && !ok {
				return false
			}
		case "config":
			if _, ok := v.(record); v != nil && !ok {
				return false
			}
		case "port", "sort", "interval_sec", "tolerance_ms", "update_interval_min":
			if !integer(v) {
				return false
			}
		default:
			if _, ok := v.(string); !ok {
				return false
			}
		}
	}
	return true
}
func integer(v any) bool {
	n, ok := v.(float64)
	return ok && n == math.Trunc(n) && math.Abs(n) < 1<<53
}
func problems(s snapshot) []issue {
	var out []issue
	unique := map[string]string{}
	for _, id := range keys(s) {
		r := s[id]
		typ := kind(id)
		bad := func(msg string, other ...string) {
			out = append(out, issue{reason: msg, objects: append([]string{id}, other...)})
		}
		ref := func(key, field, value string, types ...string) {
			if s[value] == nil || !slices.Contains(types, kind(value)) {
				out = append(out, issue{key + " 引用无效", []string{id, value}, id, field})
			}
		}
		if !validShape(typ, r) {
			bad("对象包含无效字段或字段类型")
			continue
		}
		if typ == "pref" {
			key := strings.TrimPrefix(id, "pref/")
			if preferenceKeys[key] == "" {
				bad("不支持的偏好设置")
			} else if key == "port.range" {
				value, ok := r["value"].([]any)
				if !ok || len(value) != 2 || !integer(value[0]) || !integer(value[1]) || int(value[0].(float64)) < 1024 || int(value[1].(float64)) > 65535 || int(value[0].(float64)) > int(value[1].(float64)) {
					bad("全局端口范围无效")
				}
			}
			continue
		}
		if !objectID.MatchString(id) || r == nil {
			bad("无效的同步对象")
			continue
		}
		name := text(r, "name")
		natural := name
		switch typ {
		case "node":
			p := asProxy(r)
			if err := p.Validate(); err != nil {
				bad(err.Error())
			}
			natural = parser.Fingerprint(p)
			if v := text(r, "subscription"); v != "" {
				ref("订阅", "subscription", v, "sub")
			}
		case "tag":
			if name == "" {
				bad("标签名称为空")
			}
		case "sub":
			u, e := url.Parse(text(r, "url"))
			if name == "" || e != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || number(r, "update_interval_min") < 0 {
				bad("订阅配置无效")
			}
			if v := text(r, "tag"); v != "" {
				ref("自动标签", "tag", v, "tag")
			}
		case "group":
			if name == "" || !slices.Contains([]string{"select", "fallback", "load-balance", "url-test"}, text(r, "strategy")) {
				bad("分组名称或策略无效")
			}
			if _, err := regexp.Compile(text(r, "name_regex")); err != nil {
				bad("分组正则表达式无效")
			}
			if v := text(r, "selected"); v != "" {
				ref("选中节点", "selected", v, "node")
			}
		case "port":
			p := number(r, "port")
			natural = fmt.Sprint(p)
			if p < 1024 || p > 65535 {
				bad("转发端口超出范围")
			}
			ref("转发目标", "target", text(r, "target"), "node", "group")
			if strings.ContainsAny(text(r, "auth_user"), ":@") || (text(r, "auth_user") == "") != (text(r, "auth_pass") == "") {
				bad("端口认证信息不完整")
			}
		}
		key := typ + ":" + natural
		if prev, ok := unique[key]; ok {
			bad("对象唯一标识重复，请选择保留哪一端的配置", prev)
		}
		unique[key] = id
		for _, k := range keys(r) {
			prefix, v, ok := strings.Cut(k, ":")
			if !ok {
				continue
			}
			switch prefix {
			case "link":
				ref("标签", k, v, "tag")
			case "rule":
				ref("自动规则", k, v, "tag", "sub")
			case "member":
				ref("手动成员", k, v, "node")
			}
		}
	}
	return out
}
func validate(s snapshot) error {
	if s == nil {
		return errors.New("快照缺少配置内容")
	}
	if issues := problems(s); len(issues) > 0 {
		return fmt.Errorf("配置校验失败：%s（%s）", issues[0].reason, issues[0].objects[0])
	}
	return nil
}
func decodeRow(r record, v any) error {
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}
func byID[T any](rows []T, model func(*T) *store.Model) map[string]T {
	out := map[string]T{}
	for i := range rows {
		out[model(&rows[i]).SyncID] = rows[i]
	}
	return out
}

// Remove changed rows before reinserting them, so edits exchanging two unique
// names or ports can succeed. Untouched objects and all local numeric IDs survive.
func removeChanged[T any](tx *gorm.DB, rows []T, model func(*T) *store.Model, changed map[string]bool, ids map[string]uint, links any, ownerColumn string) error {
	var replaced []uint
	for i := range rows {
		m := model(&rows[i])
		ids[m.SyncID] = m.ID
		if changed[m.SyncID] {
			replaced = append(replaced, m.ID)
		}
	}
	for batch := range slices.Chunk(replaced, 400) {
		if links != nil {
			if err := tx.Where(ownerColumn+" IN ?", batch).Delete(links).Error; err != nil {
				return err
			}
		}
		if err := tx.Delete(new(T), batch).Error; err != nil {
			return err
		}
	}
	return nil
}
func (l *localData) apply(tx *gorm.DB, s snapshot, scope []string) error {
	if err := validate(s); err != nil {
		return err
	}
	changed := map[string]bool{}
	for _, id := range union(l.rows, s) {
		if !reflect.DeepEqual(l.rows[id], s[id]) {
			changed[id] = true
		}
	}
	ids := map[string]uint{}
	if err := removeChanged(tx, l.ports, func(v *store.PortBinding) *store.Model { return &v.Model }, changed, ids, nil, ""); err != nil {
		return err
	}
	if err := removeChanged(tx, l.groups, func(v *store.ProxyGroup) *store.Model { return &v.Model }, changed, ids, &store.GroupMember{}, "group_id"); err != nil {
		return err
	}
	if err := removeChanged(tx, l.nodes, func(v *store.Node) *store.Model { return &v.Model }, changed, ids, &store.NodeTag{}, "node_id"); err != nil {
		return err
	}
	if err := removeChanged(tx, l.subs, func(v *store.Subscription) *store.Model { return &v.Model }, changed, ids, nil, ""); err != nil {
		return err
	}
	if err := removeChanged(tx, l.tags, func(v *store.Tag) *store.Model { return &v.Model }, changed, ids, nil, ""); err != nil {
		return err
	}
	tags := byID(l.tags, func(x *store.Tag) *store.Model { return &x.Model })
	subs := byID(l.subs, func(x *store.Subscription) *store.Model { return &x.Model })
	nodes := byID(l.nodes, func(x *store.Node) *store.Model { return &x.Model })
	groups := byID(l.groups, func(x *store.ProxyGroup) *store.Model { return &x.Model })
	ports := byID(l.ports, func(x *store.PortBinding) *store.Model { return &x.Model })
	ptr := func(v string) *uint {
		if v == "" {
			return nil
		}
		n := ids[v]
		return &n
	}
	var links []store.NodeTag
	var members []store.GroupMember
	ordered := keys(s)
	for _, typ := range []string{"tag", "sub", "node", "group", "port"} {
		for _, id := range ordered {
			if kind(id) != typ || !changed[id] {
				continue
			}
			r := s[id]
			var row any
			var m *store.Model
			switch typ {
			case "tag":
				v := tags[id]
				row, m = &v, &v.Model
			case "sub":
				v := subs[id]
				v.TagID = ptr(text(r, "tag"))
				row, m = &v, &v.Model
			case "node":
				v := nodes[id]
				v.SubscriptionID = ptr(text(r, "subscription"))
				v.RawURI = text(r, "raw_uri")
				v.Fingerprint = parser.Fingerprint(asProxy(r))
				v.Config = nil
				row, m = &v, &v.Model
			case "group":
				v := groups[id]
				v.SelectedNodeID = ptr(text(r, "selected"))
				v.AutoRule = nil
				rule := store.GroupAutoRule{Match: text(r, "match"), NameRegex: text(r, "name_regex")}
				for _, key := range keys(r) {
					value, ok := strings.CutPrefix(key, "rule:")
					if !ok {
						continue
					}
					if kind(value) == "tag" {
						rule.TagIDs = append(rule.TagIDs, ids[value])
					} else {
						rule.SubscriptionIDs = append(rule.SubscriptionIDs, ids[value])
					}
				}
				if rule.Match != "" || rule.NameRegex != "" || len(rule.TagIDs)+len(rule.SubscriptionIDs) > 0 {
					v.AutoRule, _ = json.Marshal(rule)
				}
				row, m = &v, &v.Model
			case "port":
				v := ports[id]
				target := text(r, "target")
				v.TargetType = kind(target)
				v.TargetID = ids[target]
				row, m = &v, &v.Model
			}
			if err := decodeRow(r, row); err != nil {
				return err
			}
			m.SyncID = id
			if err := tx.Create(row).Error; err != nil {
				return err
			}
			ids[id] = m.ID
			// GORM applies nonzero column defaults during Create, including to explicit false/zero values.
			corrections := map[string]any{}
			for _, k := range []string{"enabled", "udp", "interval_sec", "tolerance_ms", "update_interval_min"} {
				if val, ok := r[k]; ok {
					corrections[k] = val
				}
			}
			if len(corrections) > 0 {
				if err := tx.Model(row).UpdateColumns(corrections).Error; err != nil {
					return err
				}
			}
			for k := range r {
				if v, ok := strings.CutPrefix(k, "link:"); ok {
					links = append(links, store.NodeTag{NodeID: m.ID, TagID: ids[v]})
				}
				if v, ok := strings.CutPrefix(k, "member:"); ok {
					members = append(members, store.GroupMember{GroupID: m.ID, NodeID: ids[v], Sort: number(r, k)})
				}
			}
		}
	}
	if len(links) > 0 {
		if err := tx.CreateInBatches(links, 100).Error; err != nil {
			return err
		}
	}
	if len(members) > 0 {
		if err := tx.CreateInBatches(members, 100).Error; err != nil {
			return err
		}
	}
	for k, cat := range preferenceKeys {
		if !includesScope(scope, cat) || !changed["pref/"+k] {
			continue
		}
		r, ok := s["pref/"+k]
		if !ok {
			if err := tx.Where("name = ?", k).Delete(&store.Setting{}).Error; err != nil {
				return err
			}
			continue
		}
		b, _ := json.Marshal(r["value"])
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&store.Setting{Key: k, Value: string(b)}).Error; err != nil {
			return err
		}
	}
	return nil
}
