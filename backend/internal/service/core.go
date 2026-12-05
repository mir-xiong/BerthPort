package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"berthport/internal/core"
	"berthport/internal/store"
)

// SetCore 接入内核管理器：数据变化时自动重新下发配置
func (s *Service) SetCore(m *core.Manager) {
	s.core = m
	s.OnChange(m.MarkDirty)
}

func (s *Service) CoreManager() *core.Manager { return s.core }

func (s *Service) listenAddr(b *store.PortBinding, lanDefault bool) (string, bool) {
	lan := lanDefault
	if b.ListenLAN != nil {
		lan = *b.ListenLAN
	}
	if lan {
		return "0.0.0.0", true
	}
	return "127.0.0.1", false
}

// BuildSnapshot 实现 core.Loader：只包含当前内核支持、已启用且未失效的节点
func (s *Service) BuildSnapshot(caps core.Capabilities) (*core.Snapshot, map[uint]core.PortState, error) {
	var lanDefault, requireAuth bool
	s.setting(SetPortListenLAN, &lanDefault)
	s.setting(SetPortRequireAuth, &requireAuth)

	snap := &core.Snapshot{
		TestURL:  s.settingString(SetTestURL),
		LogLevel: s.settingString(SetCoreLogLevel),
	}

	var nodes []store.Node
	if err := s.db.Where("enabled = ? AND status = ?", true, store.NodeStatusActive).Order("sort, id").Find(&nodes).Error; err != nil {
		return nil, nil, err
	}
	loaded := map[uint]bool{}
	for i := range nodes {
		if !caps.SupportsProtocol(nodes[i].Protocol) {
			continue
		}
		n := &nodes[i]
		sn := core.SnapNode{ID: n.ID, OriginalName: n.OriginalName, Proxy: ToProxy(n)}
		if n.SubscriptionID != nil {
			sn.SubscriptionID = *n.SubscriptionID
		}
		snap.Nodes = append(snap.Nodes, sn)
		loaded[nodes[i].ID] = true
	}

	var groups []store.ProxyGroup
	if err := s.db.Where("enabled = ?", true).Order("sort, id").Find(&groups).Error; err != nil {
		return nil, nil, err
	}
	idx, err := s.loadMemberIndex()
	if err != nil {
		return nil, nil, err
	}
	groupErr := map[uint]string{}
	loadedGroups := map[uint]bool{}
	for i := range groups {
		g := &groups[i]
		strategy, ok := caps.Strategy(g.Strategy)
		if !ok {
			groupErr[g.ID] = "当前内核不支持该分组策略: " + g.Strategy
			continue
		}
		var members []uint
		for _, m := range idx.members(g) {
			if loaded[m.NodeID] {
				members = append(members, m.NodeID)
			}
		}
		if len(members) == 0 {
			groupErr[g.ID] = "分组没有可用的节点"
			continue
		}
		sg := core.SnapGroup{
			ID: g.ID, Strategy: strategy, TestURL: g.TestURL, IntervalSec: g.IntervalSec,
			ToleranceMs: g.ToleranceMs, LBStrategy: g.LBStrategy, Members: members,
		}
		if g.SelectedNodeID != nil && containsID(members, *g.SelectedNodeID) {
			sg.Selected = g.SelectedNodeID
		}
		snap.Groups = append(snap.Groups, sg)
		loadedGroups[g.ID] = true
	}

	var bindings []store.PortBinding
	if err := s.db.Order("port").Find(&bindings).Error; err != nil {
		return nil, nil, err
	}
	pre := map[uint]core.PortState{}
	for i := range bindings {
		b := &bindings[i]
		if !b.Enabled {
			pre[b.ID] = core.PortState{State: core.PortDisabled}
			continue
		}
		listen, lan := s.listenAddr(b, lanDefault)
		if lan && requireAuth && (b.AuthUser == "" || b.AuthPass == "") {
			pre[b.ID] = core.PortState{State: core.PortError, Error: "开放局域网的端口必须设置用户名和密码"}
			continue
		}
		var target string
		switch b.TargetType {
		case store.TargetNode:
			if !loaded[b.TargetID] {
				pre[b.ID] = core.PortState{State: core.PortError, Error: s.nodeUnavailableReason(b.TargetID, caps)}
				continue
			}
			target = core.NodeTag(b.TargetID)
		case store.TargetGroup:
			if !loadedGroups[b.TargetID] {
				reason := groupErr[b.TargetID]
				if reason == "" {
					reason = "分组不存在或已停用"
				}
				pre[b.ID] = core.PortState{State: core.PortError, Error: reason}
				continue
			}
			target = core.GroupTag(b.TargetID)
		}
		snap.Ports = append(snap.Ports, core.SnapPort{
			ID: b.ID, Port: b.Port, Listen: listen, Target: target,
			Username: b.AuthUser, Password: b.AuthPass, UDP: b.UDP,
		})
	}
	return snap, pre, nil
}

func (s *Service) nodeUnavailableReason(id uint, caps core.Capabilities) string {
	n, err := s.getNode(id)
	switch {
	case err != nil:
		return "节点不存在"
	case !n.Enabled:
		return "节点已停用"
	case n.Status == store.NodeStatusStale:
		return "节点已失效（订阅中已不存在）"
	case !caps.SupportsProtocol(n.Protocol):
		return "当前内核不支持该协议: " + n.Protocol
	}
	return "节点不可用"
}

func containsID(ids []uint, id uint) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

func (s *Service) requireCore() (core.Core, error) {
	if s.core == nil || s.core.Core() == nil {
		return nil, errInvalid("内核未启动")
	}
	return s.core.Core(), nil
}

// TestNodesDelay 测试节点延迟并保存结果；返回节点 ID -> 毫秒（-1 表示超时或失败）
func (s *Service) TestNodesDelay(ctx context.Context, ids []uint) (map[uint]int, error) {
	c, err := s.requireCore()
	if err != nil {
		return nil, err
	}
	ids = uniq(ids)
	if len(ids) == 0 {
		return nil, errInvalid("未选择节点")
	}
	timeout := time.Duration(s.settingInt(SetTestTimeoutMs)) * time.Millisecond
	results := c.TestDelay(ctx, ids, s.settingString(SetTestURL), timeout)

	now := time.Now()
	for id, delay := range results {
		if err := s.db.Model(&store.Node{}).Where("id = ?", id).
			Updates(map[string]any{"last_delay_ms": delay, "last_tested_at": now}).Error; err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (s *Service) TestGroupDelay(ctx context.Context, id uint) (map[uint]int, error) {
	members, err := s.GroupMembers(id)
	if err != nil {
		return nil, err
	}
	ids := make([]uint, len(members))
	for i, m := range members {
		ids[i] = m.NodeID
	}
	if len(ids) == 0 {
		return map[uint]int{}, nil
	}
	return s.TestNodesDelay(ctx, ids)
}

// CompatReport 切换内核前的兼容性检查
type CompatReport struct {
	Kind             core.Kind `json:"kind"`
	UnsupportedNodes []string  `json:"unsupported_nodes"`
	DegradedGroups   []string  `json:"degraded_groups"`
	DisabledGroups   []string  `json:"disabled_groups"`
	AffectedPorts    []int     `json:"affected_ports"`
}

func (s *Service) CoreCompat(caps core.Capabilities, kind core.Kind) (*CompatReport, error) {
	r := &CompatReport{Kind: kind, UnsupportedNodes: []string{}, DegradedGroups: []string{}, DisabledGroups: []string{}, AffectedPorts: []int{}}

	var nodes []store.Node
	if err := s.db.Select("id, name, protocol").Where("enabled = ? AND status = ?", true, store.NodeStatusActive).Find(&nodes).Error; err != nil {
		return nil, err
	}
	badNodes := map[uint]bool{}
	for _, n := range nodes {
		if !caps.SupportsProtocol(n.Protocol) {
			badNodes[n.ID] = true
			r.UnsupportedNodes = append(r.UnsupportedNodes, fmt.Sprintf("%s (%s)", n.Name, n.Protocol))
		}
	}

	var groups []store.ProxyGroup
	if err := s.db.Where("enabled = ?", true).Find(&groups).Error; err != nil {
		return nil, err
	}
	badGroups := map[uint]bool{}
	for _, g := range groups {
		eff, ok := caps.Strategy(g.Strategy)
		switch {
		case !ok:
			badGroups[g.ID] = true
			r.DisabledGroups = append(r.DisabledGroups, fmt.Sprintf("%s (%s)", g.Name, g.Strategy))
		case eff != g.Strategy:
			r.DegradedGroups = append(r.DegradedGroups, fmt.Sprintf("%s (%s → %s)", g.Name, g.Strategy, eff))
		}
	}

	var bindings []store.PortBinding
	if err := s.db.Where("enabled = ?", true).Order("port").Find(&bindings).Error; err != nil {
		return nil, err
	}
	for _, b := range bindings {
		if (b.TargetType == store.TargetNode && badNodes[b.TargetID]) || (b.TargetType == store.TargetGroup && badGroups[b.TargetID]) {
			r.AffectedPorts = append(r.AffectedPorts, b.Port)
		}
	}
	return r, nil
}

// SwitchCore 切换内核并保存设置
func (s *Service) SwitchCore(ctx context.Context, kind string) error {
	k, err := core.ParseKind(kind)
	if err != nil {
		return errInvalid("%s", err.Error())
	}
	if s.core == nil {
		return errInvalid("内核未启动")
	}
	if err := s.core.Switch(ctx, k); err != nil {
		return errInvalid("切换内核失败: %s", strings.TrimSpace(err.Error()))
	}
	return s.UpdateSettings(map[string]any{SetCoreKind: string(k)})
}

// CoreKindSetting 返回设置中的内核类型
func (s *Service) CoreKindSetting() core.Kind {
	k, err := core.ParseKind(s.settingString(SetCoreKind))
	if err != nil {
		return core.KindMihomo
	}
	return k
}

// SingBoxPath sing-box 可执行文件路径
func (s *Service) SingBoxPath() string {
	return s.settingString(SetCoreSingBoxPath)
}
