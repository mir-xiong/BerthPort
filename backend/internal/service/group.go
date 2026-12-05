package service

import (
	"encoding/json"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"berthport/internal/store"
)

type GroupInput struct {
	Name        string               `json:"name"`
	Strategy    string               `json:"strategy"`
	TestURL     string               `json:"test_url"`
	IntervalSec int                  `json:"interval_sec"`
	ToleranceMs int                  `json:"tolerance_ms"`
	LBStrategy  string               `json:"lb_strategy"`
	AutoRule    *store.GroupAutoRule `json:"auto_rule"`
	Enabled     *bool                `json:"enabled"`
	NodeIDs     []uint               `json:"node_ids"` // 手动成员，为 nil 时不修改
}

type GroupView struct {
	store.ProxyGroup
	AutoRule     *store.GroupAutoRule `json:"auto_rule"`
	MemberCount  int                  `json:"member_count"`
	ManualCount  int                  `json:"manual_count"`
	SelectedName string               `json:"selected_name"`
}

// 成员来源
const (
	MemberManual = "manual"
	MemberAuto   = "auto"
)

type GroupMemberView struct {
	NodeID      uint   `json:"node_id"`
	Name        string `json:"name"`
	Protocol    string `json:"protocol"`
	Source      string `json:"source"`
	LastDelayMs *int   `json:"last_delay_ms"`
}

var validStrategies = map[string]bool{
	store.StrategySelect: true, store.StrategyURLTest: true,
	store.StrategyFallback: true, store.StrategyLoadBalance: true,
}

func parseRule(b []byte) *store.GroupAutoRule {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	var r store.GroupAutoRule
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

func ruleEmpty(r *store.GroupAutoRule) bool {
	return r == nil || (len(r.TagIDs) == 0 && len(r.SubscriptionIDs) == 0 && strings.TrimSpace(r.NameRegex) == "")
}

func (s *Service) validateGroup(in *GroupInput, excludeID uint) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errInvalid("分组名称不能为空")
	}
	var count int64
	if err := s.db.Model(&store.ProxyGroup{}).Where("name = ? AND id <> ?", in.Name, excludeID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return errConflict("分组已存在: %s", in.Name)
	}
	if !validStrategies[in.Strategy] {
		return errInvalid("未知的分组策略: %s", in.Strategy)
	}
	if in.Strategy == store.StrategyLoadBalance {
		switch in.LBStrategy {
		case "":
			in.LBStrategy = "consistent-hashing"
		case "consistent-hashing", "round-robin":
		default:
			return errInvalid("未知的负载均衡方式: %s", in.LBStrategy)
		}
	} else {
		in.LBStrategy = ""
	}
	if in.IntervalSec <= 0 {
		in.IntervalSec = 300
	}
	if in.ToleranceMs <= 0 {
		in.ToleranceMs = 50
	}
	if r := in.AutoRule; r != nil {
		if r.Match != "all" {
			r.Match = "any"
		}
		r.TagIDs, r.SubscriptionIDs = uniq(r.TagIDs), uniq(r.SubscriptionIDs)
		if r.NameRegex != "" {
			if _, err := regexp.Compile(r.NameRegex); err != nil {
				return errInvalid("名称正则无效: %s", err.Error())
			}
		}
		if ruleEmpty(r) {
			in.AutoRule = nil
		}
	}
	return nil
}

func (in *GroupInput) columns() map[string]any {
	var rule []byte
	if in.AutoRule != nil {
		rule, _ = json.Marshal(in.AutoRule)
	}
	m := map[string]any{
		"name": in.Name, "strategy": in.Strategy, "test_url": strings.TrimSpace(in.TestURL),
		"interval_sec": in.IntervalSec, "tolerance_ms": in.ToleranceMs, "lb_strategy": in.LBStrategy,
		"auto_rule": rule,
	}
	if in.Enabled != nil {
		m["enabled"] = *in.Enabled
	}
	return m
}

func (s *Service) CreateGroup(in GroupInput) (*GroupView, error) {
	if err := s.validateGroup(&in, 0); err != nil {
		return nil, err
	}
	cols := in.columns()
	g := store.ProxyGroup{
		Name: in.Name, Strategy: in.Strategy, TestURL: cols["test_url"].(string), IntervalSec: in.IntervalSec,
		ToleranceMs: in.ToleranceMs, LBStrategy: in.LBStrategy, AutoRule: cols["auto_rule"].([]byte),
		Enabled: in.Enabled == nil || *in.Enabled,
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&g).Error; err != nil {
			return err
		}
		return addGroupMembersTx(tx, g.ID, in.NodeIDs)
	})
	if err != nil {
		return nil, err
	}
	s.changed()
	return s.GetGroup(g.ID)
}

func (s *Service) UpdateGroup(id uint, in GroupInput) (*GroupView, error) {
	if _, err := s.getGroup(id); err != nil {
		return nil, err
	}
	if err := s.validateGroup(&in, id); err != nil {
		return nil, err
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&store.ProxyGroup{}).Where("id = ?", id).Updates(in.columns()).Error; err != nil {
			return err
		}
		if in.NodeIDs == nil {
			return nil
		}
		return setGroupMembersTx(tx, id, in.NodeIDs)
	})
	if err != nil {
		return nil, err
	}
	s.changed()
	return s.GetGroup(id)
}

func (s *Service) DeleteGroup(id uint) ([]PortRef, error) {
	if _, err := s.getGroup(id); err != nil {
		return nil, err
	}
	ports, err := s.portsOf(store.TargetGroup, []uint{id})
	if err != nil {
		return nil, err
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error { return deleteGroupTx(tx, id) }); err != nil {
		return nil, err
	}
	s.changed()
	return nonNil(ports), nil
}

func (s *Service) getGroup(id uint) (*store.ProxyGroup, error) {
	var g store.ProxyGroup
	if err := s.db.First(&g, id).Error; err != nil {
		return nil, notFoundOr(err, "分组")
	}
	return &g, nil
}

func (s *Service) GetGroup(id uint) (*GroupView, error) {
	g, err := s.getGroup(id)
	if err != nil {
		return nil, err
	}
	views, err := s.groupViews([]store.ProxyGroup{*g})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func (s *Service) ListGroups() ([]GroupView, error) {
	var groups []store.ProxyGroup
	if err := s.db.Order("sort, id").Find(&groups).Error; err != nil {
		return nil, err
	}
	return s.groupViews(groups)
}

func (s *Service) groupViews(groups []store.ProxyGroup) ([]GroupView, error) {
	idx, err := s.loadMemberIndex()
	if err != nil {
		return nil, err
	}
	views := make([]GroupView, len(groups))
	for i, g := range groups {
		members := idx.members(&g)
		manual := 0
		for _, m := range members {
			if m.Source == MemberManual {
				manual++
			}
		}
		views[i] = GroupView{ProxyGroup: g, AutoRule: parseRule(g.AutoRule), MemberCount: len(members), ManualCount: manual}
		if g.SelectedNodeID != nil {
			if n, ok := idx.nodes[*g.SelectedNodeID]; ok {
				views[i].SelectedName = n.Name
			}
		}
	}
	return views, nil
}

// GroupMembers 分组的有效成员：手动成员 ∪ 自动规则匹配的节点，排除已禁用和已失效的节点
func (s *Service) GroupMembers(id uint) ([]GroupMemberView, error) {
	g, err := s.getGroup(id)
	if err != nil {
		return nil, err
	}
	idx, err := s.loadMemberIndex()
	if err != nil {
		return nil, err
	}
	return idx.members(g), nil
}

// SetGroupMembers 覆盖手动成员
func (s *Service) SetGroupMembers(id uint, nodeIDs []uint) error {
	if _, err := s.getGroup(id); err != nil {
		return err
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error { return setGroupMembersTx(tx, id, nodeIDs) }); err != nil {
		return err
	}
	s.changed()
	return nil
}

// SelectGroupNode 设置 select 策略分组当前使用的节点
func (s *Service) SelectGroupNode(id, nodeID uint) error {
	g, err := s.getGroup(id)
	if err != nil {
		return err
	}
	if g.Strategy != store.StrategySelect {
		return errInvalid("只有 select 策略的分组可以手动切换节点")
	}
	members, err := s.GroupMembers(id)
	if err != nil {
		return err
	}
	found := false
	for _, m := range members {
		if m.NodeID == nodeID {
			found = true
			break
		}
	}
	if !found {
		return errInvalid("该节点不是分组的有效成员")
	}
	if err := s.db.Model(g).Update("selected_node_id", nodeID).Error; err != nil {
		return err
	}
	// 直接切换内核中的选择，立即生效；分组尚未加载到内核时走完整下发
	if s.core != nil {
		if c := s.core.Core(); c != nil && c.Running() && c.SelectGroupNode(id, nodeID) == nil {
			return nil
		}
	}
	s.changed()
	return nil
}

func setGroupMembersTx(tx *gorm.DB, groupID uint, nodeIDs []uint) error {
	if err := tx.Where("group_id = ?", groupID).Delete(&store.GroupMember{}).Error; err != nil {
		return err
	}
	return addGroupMembersTx(tx, groupID, nodeIDs)
}

func addGroupMembersTx(tx *gorm.DB, groupID uint, nodeIDs []uint) error {
	nodeIDs = uniq(nodeIDs)
	if len(nodeIDs) == 0 {
		return nil
	}
	var count int64
	if err := tx.Model(&store.ProxyGroup{}).Where("id = ?", groupID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return errNotFound("分组")
	}
	if err := validateMemberNodes(tx, nodeIDs); err != nil {
		return err
	}

	// 新成员排在已有成员之后
	var maxSort int
	if err := tx.Model(&store.GroupMember{}).Where("group_id = ?", groupID).
		Select("COALESCE(MAX(sort), 0)").Scan(&maxSort).Error; err != nil {
		return err
	}
	rows := make([]store.GroupMember, len(nodeIDs))
	for i, id := range nodeIDs {
		rows[i] = store.GroupMember{GroupID: groupID, NodeID: id, Sort: maxSort + i + 1}
	}
	return tx.Clauses(onConflictIgnore()).Create(&rows).Error
}

func validateMemberNodes(tx *gorm.DB, ids []uint) error {
	var count int64
	if err := tx.Model(&store.Node{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
		return err
	}
	if int(count) != len(ids) {
		return errInvalid("包含不存在的节点")
	}
	return nil
}

func addNodesToGroupsTx(tx *gorm.DB, nodeIDs, groupIDs []uint, names []string) error {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if len([]rune(name)) > 128 {
			return errInvalid("分组名称不能超过 128 个字符")
		}
		var group store.ProxyGroup
		if err := tx.Where(&store.ProxyGroup{Name: name}).Attrs(store.ProxyGroup{Strategy: store.StrategySelect, Enabled: true}).FirstOrCreate(&group).Error; err != nil {
			return err
		}
		groupIDs = append(groupIDs, group.ID)
	}
	groupIDs = uniq(groupIDs)
	if len(groupIDs) == 0 {
		return errInvalid("未选择分组")
	}
	for _, id := range groupIDs {
		if err := addGroupMembersTx(tx, id, nodeIDs); err != nil {
			return err
		}
	}
	return nil
}

type NodeGroup struct {
	ID     uint   `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

// 只计算当前页节点的归属。手动关系在节点停用时仍保留，规则只匹配可用节点。
func (s *Service) groupsOfNodes(nodes []store.Node, ids []uint, tags map[uint][]TagBrief) (map[uint][]NodeGroup, error) {
	out := map[uint][]NodeGroup{}
	if len(nodes) == 0 {
		return out, nil
	}
	var groups []store.ProxyGroup
	if err := s.db.Select("id, name, auto_rule").Order("sort, id").Find(&groups).Error; err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return out, nil
	}
	var manual []store.GroupMember
	if err := s.db.Where("node_id IN ?", ids).Find(&manual).Error; err != nil {
		return nil, err
	}
	idx := memberIndex{nodes: map[uint]*memberNode{}, manual: map[uint][]uint{}}
	for _, m := range manual {
		idx.manual[m.GroupID] = append(idx.manual[m.GroupID], m.NodeID)
	}
	for _, n := range nodes {
		member := &memberNode{ID: n.ID, Name: n.Name, OriginalName: n.OriginalName, SubscriptionID: n.SubscriptionID, tags: map[uint]bool{}}
		for _, tag := range tags[n.ID] {
			member.tags[tag.ID] = true
		}
		idx.nodes[n.ID] = member
		if n.Enabled && n.Status == store.NodeStatusActive {
			idx.order = append(idx.order, member)
		}
	}
	for _, g := range groups {
		for _, member := range idx.members(&g) {
			out[member.NodeID] = append(out[member.NodeID], NodeGroup{ID: g.ID, Name: g.Name, Source: member.Source})
		}
	}
	return out, nil
}

// ---------- 成员计算 ----------

type memberNode struct {
	ID             uint
	Name           string
	OriginalName   string
	Protocol       string
	SubscriptionID *uint
	Sort           int
	LastDelayMs    *int
	tags           map[uint]bool
}

// memberIndex 一次性加载计算成员所需的数据，避免每个分组各查一遍
type memberIndex struct {
	nodes  map[uint]*memberNode
	order  []*memberNode // 按 sort, id 排序的可用节点
	manual map[uint][]uint
}

func (s *Service) loadMemberIndex() (*memberIndex, error) {
	var nodes []*memberNode
	err := s.db.Model(&store.Node{}).
		Select("id, name, original_name, protocol, subscription_id, sort, last_delay_ms").
		Where("enabled = ? AND status = ?", true, store.NodeStatusActive).
		Order("sort, id").Scan(&nodes).Error
	if err != nil {
		return nil, err
	}
	idx := &memberIndex{nodes: make(map[uint]*memberNode, len(nodes)), order: nodes, manual: map[uint][]uint{}}
	for _, n := range nodes {
		n.tags = map[uint]bool{}
		idx.nodes[n.ID] = n
	}

	var nts []store.NodeTag
	if err := s.db.Find(&nts).Error; err != nil {
		return nil, err
	}
	for _, nt := range nts {
		if n, ok := idx.nodes[nt.NodeID]; ok {
			n.tags[nt.TagID] = true
		}
	}

	var gms []store.GroupMember
	if err := s.db.Order("group_id, sort, node_id").Find(&gms).Error; err != nil {
		return nil, err
	}
	for _, gm := range gms {
		idx.manual[gm.GroupID] = append(idx.manual[gm.GroupID], gm.NodeID)
	}
	return idx, nil
}

func (idx *memberIndex) members(g *store.ProxyGroup) []GroupMemberView {
	out := []GroupMemberView{}
	seen := map[uint]bool{}
	add := func(n *memberNode, source string) {
		if seen[n.ID] {
			return
		}
		seen[n.ID] = true
		out = append(out, GroupMemberView{NodeID: n.ID, Name: n.Name, Protocol: n.Protocol, Source: source, LastDelayMs: n.LastDelayMs})
	}

	for _, id := range idx.manual[g.ID] {
		if n, ok := idx.nodes[id]; ok {
			add(n, MemberManual)
		}
	}

	rule := parseRule(g.AutoRule)
	if ruleEmpty(rule) {
		return out
	}
	var re *regexp.Regexp
	if rule.NameRegex != "" {
		re, _ = regexp.Compile(rule.NameRegex)
	}
	for _, n := range idx.order {
		if matchRule(rule, re, n) {
			add(n, MemberAuto)
		}
	}
	return out
}

// matchRule 只计算规则里填写了的条件；any 满足任一即可，all 需全部满足
func matchRule(r *store.GroupAutoRule, re *regexp.Regexp, n *memberNode) bool {
	var results []bool
	if len(r.TagIDs) > 0 {
		hit := false
		for _, t := range r.TagIDs {
			if n.tags[t] {
				hit = true
				break
			}
		}
		results = append(results, hit)
	}
	if len(r.SubscriptionIDs) > 0 {
		hit := false
		for _, sid := range r.SubscriptionIDs {
			if n.SubscriptionID != nil && *n.SubscriptionID == sid {
				hit = true
				break
			}
		}
		results = append(results, hit)
	}
	if re != nil {
		results = append(results, re.MatchString(n.Name) || re.MatchString(n.OriginalName))
	}

	if len(results) == 0 {
		return false
	}
	all := r.Match == "all"
	for _, ok := range results {
		if all && !ok {
			return false
		}
		if !all && ok {
			return true
		}
	}
	return all
}
