// Package core 代理内核抽象：Snapshot（与内核无关的完整配置）+ 各内核实现 + 管理器
package core

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"berthport/internal/parser"
)

type Kind string

const (
	KindMihomo  Kind = "mihomo"
	KindSingBox Kind = "sing-box"
)

func ParseKind(s string) (Kind, error) {
	switch Kind(s) {
	case KindMihomo, KindSingBox:
		return Kind(s), nil
	}
	return "", fmt.Errorf("未知的内核: %s", s)
}

// 内核中的命名，见 docs/架构说明.md 3.2
func NodeTag(id uint) string  { return "n" + strconv.FormatUint(uint64(id), 10) }
func GroupTag(id uint) string { return "g" + strconv.FormatUint(uint64(id), 10) }
func PortTag(port int) string { return "p" + strconv.Itoa(port) }

type SnapNode struct {
	ID             uint
	SubscriptionID uint // 0 表示无所属订阅
	OriginalName   string
	Proxy          *parser.Proxy
}

type SnapGroup struct {
	ID          uint
	Strategy    string // 已按内核能力降级后的策略
	TestURL     string
	IntervalSec int
	ToleranceMs int
	LBStrategy  string
	Members     []uint // 节点 ID，保证都在 Snapshot.Nodes 中
	Selected    *uint
}

type SnapPort struct {
	ID       uint
	Port     int
	Listen   string // 127.0.0.1 或 0.0.0.0
	Target   string // NodeTag / GroupTag
	Username string
	Password string
	UDP      bool
}

type Snapshot struct {
	Nodes    []SnapNode
	Groups   []SnapGroup
	Ports    []SnapPort
	TestURL  string
	LogLevel string
}

// 端口运行状态
const (
	PortRunning  = "running"
	PortError    = "error"
	PortDisabled = "disabled"
	PortPending  = "pending" // 已保存，等待内核下发
)

type PortState struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type ApplyResult struct {
	Ports      map[uint]PortState
	NodeErrors map[uint]string
}

type Status struct {
	NodeErrors map[uint]string      `json:"node_errors,omitempty"`
	Kind       Kind                 `json:"kind"`
	Running    bool                 `json:"running"`
	Version    string               `json:"version"`
	StartedAt  *time.Time           `json:"started_at"`
	LastError  string               `json:"last_error"`
	AppliedAt  *time.Time           `json:"applied_at"`
	Ports      map[uint]PortState   `json:"ports"` // 端口绑定 ID -> 状态
	Groups     map[uint]GroupStatus `json:"groups"`
}

// GroupStatus 分组当前实际使用的节点
type GroupStatus struct {
	Now uint `json:"now"`
}

// Capabilities 内核对协议和分组策略的支持情况，用于生成 Snapshot 和兼容性检查
type Capabilities interface {
	SupportsProtocol(protocol string) bool
	// Strategy 返回实际使用的策略；ok=false 表示不支持该策略
	Strategy(strategy string) (effective string, ok bool)
}

type Core interface {
	Capabilities
	Kind() Kind
	Version() string
	// Apply 首次调用时启动内核，之后热加载。返回端口状态和未能加载的节点
	Apply(ctx context.Context, snap *Snapshot) (*ApplyResult, error)
	Stop() error
	Running() bool
	// TestDelay 返回节点 ID -> 延迟毫秒，失败为 -1
	TestDelay(ctx context.Context, nodeIDs []uint, url string, timeout time.Duration) map[uint]int
	SelectGroupNode(groupID, nodeID uint) error
	// GroupNow 返回分组当前实际使用的节点
	GroupNow(groupID uint) (uint, bool)
}

// LogFunc 内核日志回调
type LogFunc func(level, msg string)

// filterUnavailableNodes 从运行配置中移除异常节点、空分组以及受影响的端口。
func filterUnavailableNodes(snap *Snapshot, nodeErrors map[uint]string) (*Snapshot, map[uint]PortState) {
	if len(nodeErrors) == 0 {
		return snap, map[uint]PortState{}
	}
	out := *snap
	out.Nodes = nil
	reason := map[string]string{}
	ok := map[uint]bool{}
	for _, n := range snap.Nodes {
		if msg, bad := nodeErrors[n.ID]; bad {
			reason[NodeTag(n.ID)] = msg
			continue
		}
		out.Nodes = append(out.Nodes, n)
		ok[n.ID] = true
	}

	out.Groups = nil
	for _, g := range snap.Groups {
		var members []uint
		for _, id := range g.Members {
			if ok[id] {
				members = append(members, id)
			}
		}
		if len(members) == 0 {
			reason[GroupTag(g.ID)] = "分组没有可用的节点"
			continue
		}
		if g.Selected != nil && !ok[*g.Selected] {
			g.Selected = nil
		}
		g.Members = members
		out.Groups = append(out.Groups, g)
	}

	states := map[uint]PortState{}
	out.Ports = nil
	for _, p := range snap.Ports {
		if r, bad := reason[p.Target]; bad {
			states[p.ID] = PortState{State: PortError, Error: r}
			continue
		}
		out.Ports = append(out.Ports, p)
	}
	return &out, states
}

// ---------- 端口检查（两种内核共用） ----------

// precheckPorts 对本内核尚未占用的端口尝试监听，检测是否被其他程序占用
func precheckPorts(ports []SnapPort, owned map[int]bool) (ok []SnapPort, states map[uint]PortState) {
	states = make(map[uint]PortState, len(ports))
	for _, p := range ports {
		if !owned[p.Port] {
			ln, err := net.Listen("tcp", net.JoinHostPort(p.Listen, strconv.Itoa(p.Port)))
			if err != nil {
				states[p.ID] = PortState{State: PortError, Error: "端口被占用或无法监听: " + err.Error()}
				continue
			}
			_ = ln.Close()
		}
		ok = append(ok, p)
	}
	return ok, states
}

// verifyPorts 应用配置后确认端口确实在监听
func verifyPorts(ports []SnapPort, states map[uint]PortState, wait time.Duration) map[int]bool {
	running := map[int]bool{}
	deadline := time.Now().Add(wait)
	for _, p := range ports {
		for {
			conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port)), 300*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				states[p.ID] = PortState{State: PortRunning}
				running[p.Port] = true
				break
			}
			if time.Now().After(deadline) {
				states[p.ID] = PortState{State: PortError, Error: "内核未能监听该端口"}
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return running
}
