package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"berthport/internal/parser"
	"berthport/internal/store"
)

// ---------- 能力 ----------

type mihomoCaps struct{}

func (mihomoCaps) SupportsProtocol(p string) bool { return parser.IsSupported(p) }
func (mihomoCaps) Strategy(s string) (string, bool) {
	switch s {
	case store.StrategySelect, store.StrategyURLTest, store.StrategyFallback, store.StrategyLoadBalance:
		return s, true
	}
	return "", false
}

type singBoxCaps struct{}

func (singBoxCaps) SupportsProtocol(p string) bool {
	return parser.IsSupported(p) && p != parser.ProtoSSR
}
func (singBoxCaps) Strategy(s string) (string, bool) {
	switch s {
	case store.StrategySelect, store.StrategyURLTest:
		return s, true
	case store.StrategyFallback:
		return store.StrategyURLTest, true
	}
	return "", false
}

// CapabilitiesOf 不创建内核实例即可查询其能力（用于切换前的兼容性检查）
func CapabilitiesOf(k Kind) Capabilities {
	if k == KindSingBox {
		return singBoxCaps{}
	}
	return mihomoCaps{}
}

// ---------- 配置生成 ----------

// BuildSingBoxConfig 把 Snapshot 翻译为 sing-box 配置（JSON）
func BuildSingBoxConfig(snap *Snapshot, apiAddr, secret string) ([]byte, error) {
	outbounds := make([]map[string]any, 0, len(snap.Nodes)+len(snap.Groups)+1)
	for _, n := range snap.Nodes {
		ob, err := parser.ToSingBox(n.Proxy, NodeTag(n.ID))
		if err != nil {
			return nil, fmt.Errorf("节点 %s: %w", n.Proxy.Name, err)
		}
		outbounds = append(outbounds, ob)
	}
	for _, g := range snap.Groups {
		members := make([]string, len(g.Members))
		for i, id := range g.Members {
			members[i] = NodeTag(id)
		}
		ob := map[string]any{"tag": GroupTag(g.ID), "outbounds": members}
		switch g.Strategy {
		case store.StrategySelect:
			ob["type"] = "selector"
			if g.Selected != nil {
				ob["default"] = NodeTag(*g.Selected)
			}
		case store.StrategyURLTest:
			ob["type"] = "urltest"
			ob["url"] = firstNonEmpty(g.TestURL, snap.TestURL)
			ob["interval"] = fmt.Sprintf("%ds", g.IntervalSec)
			ob["tolerance"] = g.ToleranceMs
		default:
			return nil, fmt.Errorf("sing-box 不支持分组策略: %s", g.Strategy)
		}
		outbounds = append(outbounds, ob)
	}
	outbounds = append(outbounds, map[string]any{"type": "direct", "tag": "direct"})

	inbounds := make([]map[string]any, 0, len(snap.Ports))
	rules := make([]map[string]any, 0, len(snap.Ports))
	for _, p := range snap.Ports {
		in := map[string]any{"type": "mixed", "tag": PortTag(p.Port), "listen": p.Listen, "listen_port": p.Port}
		if p.Username != "" || p.Password != "" {
			in["users"] = []map[string]string{{"username": p.Username, "password": p.Password}}
		}
		inbounds = append(inbounds, in)
		rules = append(rules, map[string]any{"inbound": []string{PortTag(p.Port)}, "outbound": p.Target})
	}

	cfg := map[string]any{
		"log":       map[string]any{"level": singBoxLogLevel(snap.LogLevel), "timestamp": false},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"route":     map[string]any{"rules": rules, "final": "direct"},
		"experimental": map[string]any{
			"clash_api": map[string]any{"external_controller": apiAddr, "secret": secret},
		},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

func singBoxLogLevel(l string) string {
	switch l {
	case "debug", "info", "error":
		return l
	case "warning":
		return "warn"
	case "silent":
		return "panic"
	}
	return "info"
}

// ---------- 进程管理 ----------

// SingBoxVersion 执行 sing-box version，返回版本号
func SingBoxVersion(ctx context.Context, path string) (string, error) {
	if path == "" {
		return "", errors.New("未配置 sing-box 路径")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return "", fmt.Errorf("无法执行 sing-box: %w", err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	fields := strings.Fields(line)
	if len(fields) == 0 || !strings.Contains(strings.ToLower(line), "sing-box") {
		return "", fmt.Errorf("不是 sing-box 可执行文件: %q", line)
	}
	return fields[len(fields)-1], nil
}

const (
	singBoxMaxRestarts   = 3
	singBoxRestartWindow = 5 * time.Minute
)

// SingBox 以子进程方式运行的 sing-box 内核。配置变化时重启进程
type SingBox struct {
	singBoxCaps
	path    string
	workDir string
	onLog   LogFunc
	version string

	mu       sync.Mutex
	cmd      *exec.Cmd
	exited   chan struct{}
	stopping bool
	apiAddr  string
	secret   string
	owned    map[int]bool
	lastSnap *Snapshot
	restarts []time.Time
}

func NewSingBox(ctx context.Context, path, workDir string, onLog LogFunc) (*SingBox, error) {
	version, err := SingBoxVersion(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}
	return &SingBox{path: path, workDir: workDir, onLog: onLog, version: version, owned: map[int]bool{}}, nil
}

func (s *SingBox) Kind() Kind      { return KindSingBox }
func (s *SingBox) Version() string { return s.version }

func (s *SingBox) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cmd != nil
}

func (s *SingBox) Apply(ctx context.Context, snap *Snapshot) (*ApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nodeErrors := map[uint]string{}
	for _, n := range snap.Nodes {
		if _, err := parser.ToSingBox(n.Proxy, NodeTag(n.ID)); err != nil {
			nodeErrors[n.ID] = err.Error()
		}
	}
	filtered, dropped := filterUnavailableNodes(snap, nodeErrors)
	ports, states := precheckPorts(filtered.Ports, s.owned)
	for id, st := range dropped {
		states[id] = st
	}
	applied := *filtered
	applied.Ports = ports

	if s.apiAddr == "" {
		addr, err := freeLocalAddr()
		if err != nil {
			return nil, err
		}
		s.apiAddr = addr
		s.secret = randomHex(16)
	}
	buf, err := BuildSingBoxConfig(&applied, s.apiAddr, s.secret)
	if err != nil {
		return nil, err
	}

	// 先校验新配置，失败时保持旧进程继续运行
	tmp := filepath.Join(s.workDir, "config.next.json")
	if err := os.WriteFile(tmp, buf, 0o600); err != nil {
		return nil, err
	}
	if out, err := exec.CommandContext(ctx, s.path, "check", "-c", tmp).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sing-box 配置校验失败: %s", strings.TrimSpace(string(out)))
	}
	cfgPath := filepath.Join(s.workDir, "config.json")
	if err := os.Rename(tmp, cfgPath); err != nil {
		return nil, err
	}

	s.stopLocked()
	if err := s.startLocked(cfgPath); err != nil {
		return nil, err
	}
	if err := s.waitAPI(5 * time.Second); err != nil {
		return nil, err
	}
	s.lastSnap = &applied
	s.owned = verifyPorts(ports, states, 3*time.Second)
	return &ApplyResult{Ports: states, NodeErrors: nodeErrors}, nil
}

func (s *SingBox) startLocked(cfgPath string) error {
	cmd := exec.Command(s.path, "run", "-c", cfgPath, "-D", s.workDir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 sing-box 失败: %w", err)
	}
	s.cmd = cmd
	s.stopping = false
	exited := make(chan struct{})
	s.exited = exited

	go s.pipeLogs(stdout)
	go func() {
		err := cmd.Wait()
		close(exited)
		s.onExit(cmd, cfgPath, err)
	}()
	return nil
}

// onExit 非主动停止的退出视为崩溃，在限定次数内自动重启
func (s *SingBox) onExit(cmd *exec.Cmd, cfgPath string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd != cmd || s.stopping {
		return
	}
	s.cmd = nil
	s.owned = map[int]bool{}
	s.log("error", fmt.Sprintf("sing-box 意外退出: %v", err))

	now := time.Now()
	recent := s.restarts[:0]
	for _, t := range s.restarts {
		if now.Sub(t) < singBoxRestartWindow {
			recent = append(recent, t)
		}
	}
	s.restarts = recent
	if len(s.restarts) >= singBoxMaxRestarts {
		s.log("error", "sing-box 短时间内多次崩溃，已停止自动重启")
		return
	}
	s.restarts = append(s.restarts, now)
	if err := s.startLocked(cfgPath); err != nil {
		s.log("error", err.Error())
	}
}

func (s *SingBox) stopLocked() {
	if s.cmd == nil {
		return
	}
	s.stopping = true
	if runtime.GOOS == "windows" {
		_ = s.cmd.Process.Kill()
	} else {
		_ = s.cmd.Process.Signal(os.Interrupt)
	}
	select {
	case <-s.exited:
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.exited
	}
	s.cmd = nil
	s.owned = map[int]bool{}
}

func (s *SingBox) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	return nil
}

func (s *SingBox) pipeLogs(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		level := "info"
		for _, l := range []string{"ERROR", "FATAL", "PANIC", "WARN", "DEBUG", "TRACE"} {
			if strings.Contains(line, l) {
				level = strings.ToLower(l)
				break
			}
		}
		s.log(level, line)
	}
}

func (s *SingBox) log(level, msg string) {
	if s.onLog != nil {
		s.onLog(level, msg)
	}
}

// ---------- clash_api ----------

func (s *SingBox) api(ctx context.Context, method, path string, body any, out any) error {
	s.mu.Lock()
	addr, secret := s.apiAddr, s.secret
	s.mu.Unlock()
	return clashAPI(ctx, addr, secret, method, path, body, out)
}

func clashAPI(ctx context.Context, addr, secret, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+addr+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("clash api %s %s: HTTP %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (s *SingBox) waitAPI(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		err := clashAPI(ctx, s.apiAddr, s.secret, http.MethodGet, "/version", nil, nil)
		cancel()
		if err == nil {
			return nil
		}
		select {
		case <-s.exited:
			return errors.New("sing-box 启动后立即退出，请查看内核日志")
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待 sing-box 启动超时: %w", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (s *SingBox) TestDelay(ctx context.Context, nodeIDs []uint, testURL string, timeout time.Duration) map[uint]int {
	out := make(map[uint]int, len(nodeIDs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	q := url.Values{"url": {testURL}, "timeout": {strconv.Itoa(int(timeout.Milliseconds()))}}
	for _, id := range nodeIDs {
		wg.Add(1)
		sem <- struct{}{}
		go func(id uint) {
			defer func() { <-sem; wg.Done() }()
			var res struct {
				Delay int `json:"delay"`
			}
			delay := -1
			tctx, cancel := context.WithTimeout(ctx, timeout+time.Second)
			defer cancel()
			if err := s.api(tctx, http.MethodGet, "/proxies/"+NodeTag(id)+"/delay?"+q.Encode(), nil, &res); err == nil && res.Delay > 0 {
				delay = res.Delay
			}
			mu.Lock()
			out[id] = delay
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	return out
}

func (s *SingBox) SelectGroupNode(groupID, nodeID uint) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return s.api(ctx, http.MethodPut, "/proxies/"+GroupTag(groupID), map[string]string{"name": NodeTag(nodeID)}, nil)
}

func (s *SingBox) GroupNow(groupID uint) (uint, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var res struct {
		Now string `json:"now"`
	}
	if err := s.api(ctx, http.MethodGet, "/proxies/"+GroupTag(groupID), nil, &res); err != nil {
		return 0, false
	}
	return parseNodeTag(res.Now)
}

func freeLocalAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
