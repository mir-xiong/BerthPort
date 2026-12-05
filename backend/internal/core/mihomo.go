package core

import (
	"context"
	"fmt"
	"maps"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	mihomoyaml "github.com/metacubex/mihomo/common/yaml"
	mihomoconfig "github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	mlog "github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
	"gopkg.in/yaml.v3"

	"berthport/internal/parser"
	"berthport/internal/store"
)

// Mihomo 进程内运行的 mihomo 内核。mihomo 使用全局状态，整个进程只能有一个实例
type Mihomo struct {
	mihomoCaps
	mu      sync.Mutex
	started bool
	owned   map[int]bool // 当前由 mihomo 监听的端口
	logStop chan struct{}
	onLog   atomic.Pointer[LogFunc]
}

var (
	mihomoOnce     sync.Once
	mihomoInstance *Mihomo
)

// mihomoEmptyConfig 不含任何节点和监听端口的配置。
// skip-auth-prefixes 为空：端口认证对本机连接同样生效（mihomo 默认对 127.0.0.1 跳过认证）
const mihomoEmptyConfig = "mode: rule\nskip-auth-prefixes: []\nrules: [\"MATCH,DIRECT\"]\n"

// NewMihomo homeDir 用于 mihomo 的缓存文件等运行时数据
func NewMihomo(homeDir string, onLog LogFunc) *Mihomo {
	mihomoOnce.Do(func() {
		_ = os.MkdirAll(homeDir, 0o755)
		C.SetHomeDir(homeDir)
		mihomoInstance = &Mihomo{owned: map[int]bool{}}
		// force=true 会改写 mihomo 的全局认证 / IP 过滤设置，而监听端口的协程会并发读取这些值；
		// 因此只在尚无任何监听端口时执行一次，之后的下发都使用 force=false
		if cfg, err := executor.ParseWithBytes([]byte(mihomoEmptyConfig)); err == nil {
			executor.ApplyConfig(cfg, true)
		}
	})
	mihomoInstance.onLog.Store(&onLog)
	return mihomoInstance
}

func (m *Mihomo) Kind() Kind { return KindMihomo }

// Version 取依赖中 mihomo 模块的版本；C.Version 只在 mihomo 自身构建时由 ldflags 注入
func (m *Mihomo) Version() string { return mihomoVersion }

var mihomoVersion = func() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/metacubex/mihomo" {
				if dep.Replace != nil {
					dep = dep.Replace
				}
				return strings.TrimPrefix(dep.Version, "v")
			}
		}
	}
	return C.Version
}()

func (m *Mihomo) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started
}

type scopedProxyName struct {
	subscriptionID uint
	name           string
}

// dialerNodeIDs 按订阅原名建立索引，允许上游排在出口之后，也允许用户修改显示名称。
func dialerNodeIDs(nodes []SnapNode) map[scopedProxyName]uint {
	ids := make(map[scopedProxyName]uint, len(nodes))
	for _, n := range nodes {
		key := scopedProxyName{n.SubscriptionID, firstNonEmpty(n.OriginalName, n.Proxy.Name)}
		if _, exists := ids[key]; exists {
			ids[key] = 0 // 同一来源中重名，不能确定上游
		} else {
			ids[key] = n.ID
		}
	}
	return ids
}

func resolveMihomoDialer(n SnapNode, name string, ids map[scopedProxyName]uint) (string, error) {
	if builtinMihomoProxy(name) {
		return name, nil
	}
	if id, ok := ids[scopedProxyName{n.SubscriptionID, name}]; ok {
		if id == 0 {
			return "", fmt.Errorf("节点 %s 的 dialer-proxy %q 匹配到多个同名节点", n.Proxy.Name, name)
		}
		return NodeTag(id), nil
	}
	if n.SubscriptionID != 0 {
		return "", fmt.Errorf("节点 %s 的 dialer-proxy %q 在该订阅中没有可用的上游节点", n.Proxy.Name, name)
	}
	return name, nil // 手动配置可能直接引用内核节点或分组标签，交给 mihomo 校验
}

func builtinMihomoProxy(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}

func mihomoProxyMap(n SnapNode, dialers map[scopedProxyName]uint) (map[string]any, error) {
	m := parser.ToClashMap(n.Proxy)
	m["name"] = NodeTag(n.ID)
	if name, ok := m["dialer-proxy"].(string); ok && name != "" {
		tag, err := resolveMihomoDialer(n, name, dialers)
		if err != nil {
			return nil, err
		}
		m["dialer-proxy"] = tag
	}
	// 默认开启 UDP，便于通过 SOCKS5 端口转发 UDP
	if _, ok := m["udp"]; !ok {
		m["udp"] = true
	}
	return m, nil
}

// BuildMihomoConfig 把 Snapshot 翻译为 mihomo 配置（YAML）
func BuildMihomoConfig(snap *Snapshot) ([]byte, error) {
	dialers := dialerNodeIDs(snap.Nodes)
	proxies := make([]map[string]any, 0, len(snap.Nodes))
	for _, n := range snap.Nodes {
		m, err := mihomoProxyMap(n, dialers)
		if err != nil {
			return nil, err
		}
		proxies = append(proxies, m)
	}

	groups := make([]map[string]any, 0, len(snap.Groups))
	for _, g := range snap.Groups {
		members := make([]string, len(g.Members))
		for i, id := range g.Members {
			members[i] = NodeTag(id)
		}
		gm := map[string]any{"name": GroupTag(g.ID), "type": g.Strategy, "proxies": members}
		if g.Strategy != store.StrategySelect {
			gm["url"] = firstNonEmpty(g.TestURL, snap.TestURL)
			gm["interval"] = g.IntervalSec
			gm["lazy"] = false
		}
		if g.Strategy == store.StrategyURLTest {
			gm["tolerance"] = g.ToleranceMs
		}
		if g.Strategy == store.StrategyLoadBalance {
			gm["strategy"] = g.LBStrategy
		}
		groups = append(groups, gm)
	}

	listeners := make([]map[string]any, 0, len(snap.Ports))
	for _, p := range snap.Ports {
		l := map[string]any{
			"name": PortTag(p.Port), "type": "mixed", "listen": p.Listen,
			"port": p.Port, "proxy": p.Target, "udp": p.UDP,
		}
		if p.Username != "" || p.Password != "" {
			l["users"] = []map[string]string{{"username": p.Username, "password": p.Password}}
		}
		listeners = append(listeners, l)
	}

	cfg := map[string]any{
		"mode":         "rule",
		"log-level":    firstNonEmpty(snap.LogLevel, "info"),
		"ipv6":         true,
		"profile":      map[string]any{"store-selected": false, "store-fake-ip": false},
		"proxies":      proxies,
		"proxy-groups": groups,
		"listeners":    listeners,
		"rules":        []string{"MATCH,DIRECT"},
	}
	return yaml.Marshal(cfg)
}

// 只在整份配置校验失败时逐个解析节点。依赖图从可用节点向下游传播，
// 分组中有任一可用节点即可保留；没有出口的循环和断链不会被加载。
func mihomoNodeErrors(snap *Snapshot) map[uint]string {
	dialers := dialerNodeIDs(snap.Nodes)
	problems := map[uint]string{}
	upstream := map[uint]string{}
	downstream := map[string][]string{}
	var ready []string
	for _, n := range snap.Nodes {
		mapping, err := mihomoProxyMap(n, dialers)
		if err != nil {
			problems[n.ID] = err.Error()
			continue
		}
		via, err := checkMihomoProxy(mapping)
		if err != nil {
			// 第三方解析错误可能包含密码或私钥原文，状态只展示出错的协议。
			problems[n.ID] = fmt.Sprintf("mihomo 无法解析 %s 节点参数", n.Proxy.Protocol)
			continue
		}
		tag := NodeTag(n.ID)
		if via == "" || builtinMihomoProxy(via) {
			ready = append(ready, tag)
			continue
		}
		upstream[n.ID] = via
		downstream[via] = append(downstream[via], tag)
	}
	for _, g := range snap.Groups {
		for _, id := range g.Members {
			tag := NodeTag(id)
			downstream[tag] = append(downstream[tag], GroupTag(g.ID))
		}
	}
	available := map[string]bool{}
	for i := 0; i < len(ready); i++ {
		tag := ready[i]
		if available[tag] {
			continue
		}
		available[tag] = true
		ready = append(ready, downstream[tag]...)
	}
	for id, via := range upstream {
		if !available[NodeTag(id)] {
			problems[id] = fmt.Sprintf("上游 %s 不可用，请检查节点配置和循环依赖", via)
		}
	}
	return problems
}

// 数据库存储的 JSON 数值是 float64。按正式配置的 YAML 编解码路径校验，
// 避免把内核可接受的整数选项（如 udp: 1）误判为浮点类型错误。
func checkMihomoProxy(mapping map[string]any) (string, error) {
	buf, err := yaml.Marshal(mapping)
	if err != nil {
		return "", err
	}
	var decoded map[string]any
	if err := mihomoyaml.Unmarshal(buf, &decoded); err != nil {
		return "", err
	}
	p, err := adapter.ParseProxy(decoded, adapter.WithTunnelForAPI(tunnel.Tunnel))
	if err != nil {
		return "", err
	}
	defer p.Close()
	return p.ProxyInfo().DialerProxy, nil
}

func parseMihomoSnapshot(snap *Snapshot) (*mihomoconfig.Config, error) {
	buf, err := BuildMihomoConfig(snap)
	if err != nil {
		return nil, err
	}
	return executor.ParseWithBytes(buf)
}

func (m *Mihomo) Apply(ctx context.Context, snap *Snapshot) (*ApplyResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ports, states := precheckPorts(snap.Ports, m.owned)
	applied := *snap
	applied.Ports = ports

	filtered := &applied
	var nodeErrors map[uint]string
	cfg, err := parseMihomoSnapshot(filtered)
	if err != nil {
		nodeErrors = mihomoNodeErrors(filtered)
		if len(nodeErrors) > 0 {
			var dropped map[uint]PortState
			filtered, dropped = filterUnavailableNodes(filtered, nodeErrors)
			maps.Copy(states, dropped)
			cfg, err = parseMihomoSnapshot(filtered)
		}
		if err != nil {
			return nil, fmt.Errorf("mihomo 配置校验失败: %w", err)
		}
	}

	if !m.started {
		m.startLogs()
	}
	executor.ApplyConfig(cfg, false)
	m.started = true

	// 恢复 select 分组的选择
	for _, g := range filtered.Groups {
		if g.Strategy == store.StrategySelect && g.Selected != nil {
			_ = m.selectLocked(g.ID, *g.Selected)
		}
	}

	m.owned = verifyPorts(filtered.Ports, states, 2*time.Second)
	return &ApplyResult{Ports: states, NodeErrors: nodeErrors}, nil
}

func (m *Mihomo) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.started {
		return nil
	}
	// 应用空配置：关闭全部监听端口并释放节点
	cfg, err := executor.ParseWithBytes([]byte(mihomoEmptyConfig))
	if err != nil {
		return err
	}
	executor.ApplyConfig(cfg, false)
	m.started = false
	m.owned = map[int]bool{}
	if m.logStop != nil {
		close(m.logStop)
		m.logStop = nil
	}
	return nil
}

func (m *Mihomo) startLogs() {
	stop := make(chan struct{})
	m.logStop = stop
	sub := mlog.Subscribe()
	go func() {
		defer mlog.UnSubscribe(sub)
		for {
			select {
			case <-stop:
				return
			case ev, ok := <-sub:
				if !ok {
					return
				}
				if fn := m.onLog.Load(); fn != nil && *fn != nil {
					(*fn)(ev.LogLevel.String(), ev.Payload)
				}
			}
		}
	}()
}

func (m *Mihomo) TestDelay(ctx context.Context, nodeIDs []uint, url string, timeout time.Duration) map[uint]int {
	proxies := tunnel.Proxies()
	out := make(map[uint]int, len(nodeIDs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for _, id := range nodeIDs {
		p, ok := proxies[NodeTag(id)]
		if !ok {
			mu.Lock()
			out[id] = -1
			mu.Unlock()
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(id uint, p C.Proxy) {
			defer func() { <-sem; wg.Done() }()
			tctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			delay := -1
			if d, err := p.URLTest(tctx, url, nil); err == nil {
				delay = int(d)
			}
			mu.Lock()
			out[id] = delay
			mu.Unlock()
		}(id, p)
	}
	wg.Wait()
	return out
}

func (m *Mihomo) SelectGroupNode(groupID, nodeID uint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.selectLocked(groupID, nodeID)
}

func (m *Mihomo) selectLocked(groupID, nodeID uint) error {
	p, ok := tunnel.Proxies()[GroupTag(groupID)]
	if !ok {
		return fmt.Errorf("分组未加载到内核")
	}
	sel, ok := p.Adapter().(outboundgroup.SelectAble)
	if !ok {
		return fmt.Errorf("该分组不支持手动选择")
	}
	return sel.Set(NodeTag(nodeID))
}

func (m *Mihomo) GroupNow(groupID uint) (uint, bool) {
	p, ok := tunnel.Proxies()[GroupTag(groupID)]
	if !ok {
		return 0, false
	}
	g, ok := p.Adapter().(interface{ Now() string })
	if !ok {
		return 0, false
	}
	return parseNodeTag(g.Now())
}

func parseNodeTag(tag string) (uint, bool) {
	if !strings.HasPrefix(tag, "n") {
		return 0, false
	}
	var id uint
	if _, err := fmt.Sscanf(tag[1:], "%d", &id); err != nil {
		return 0, false
	}
	return id, true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
