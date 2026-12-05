package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"berthport/internal/parser"
	"berthport/internal/store"
)

func TestBuildSingBoxConfig(t *testing.T) {
	snap := &Snapshot{
		TestURL: "http://t/generate_204",
		Nodes: []SnapNode{
			{ID: 1, Proxy: &parser.Proxy{Protocol: parser.ProtoTrojan, Server: "a.com", Port: 443, Config: map[string]any{"password": "pw", "sni": "a.com"}}},
			{ID: 2, Proxy: &parser.Proxy{Protocol: parser.ProtoSOCKS5, Server: "b.com", Port: 1080, Config: map[string]any{}}},
		},
		Groups: []SnapGroup{
			{ID: 1, Strategy: store.StrategySelect, Members: []uint{1, 2}, Selected: ptr(uint(2))},
			{ID: 2, Strategy: store.StrategyURLTest, Members: []uint{1, 2}, IntervalSec: 60, ToleranceMs: 30},
		},
		Ports: []SnapPort{
			{ID: 1, Port: 20001, Listen: "127.0.0.1", Target: NodeTag(1)},
			{ID: 2, Port: 20002, Listen: "0.0.0.0", Target: GroupTag(1), Username: "u", Password: "p"},
		},
		LogLevel: "warning",
	}
	buf, err := BuildSingBoxConfig(snap, "127.0.0.1:9090", "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Log       map[string]any   `json:"log"`
		Inbounds  []map[string]any `json:"inbounds"`
		Outbounds []map[string]any `json:"outbounds"`
		Route     struct {
			Rules []map[string]any `json:"rules"`
			Final string           `json:"final"`
		} `json:"route"`
	}
	if err := json.Unmarshal(buf, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Log["level"] != "warn" {
		t.Errorf("log level = %v", cfg.Log["level"])
	}
	if len(cfg.Inbounds) != 2 || cfg.Inbounds[1]["users"] == nil || cfg.Inbounds[1]["listen"] != "0.0.0.0" {
		t.Errorf("inbounds = %v", cfg.Inbounds)
	}
	// 2 节点 + 2 分组 + direct
	if len(cfg.Outbounds) != 5 {
		t.Fatalf("outbounds = %d", len(cfg.Outbounds))
	}
	sel, ut := cfg.Outbounds[2], cfg.Outbounds[3]
	if sel["type"] != "selector" || sel["default"] != "n2" || ut["type"] != "urltest" || ut["interval"] != "60s" {
		t.Errorf("groups: %v / %v", sel, ut)
	}
	if len(cfg.Route.Rules) != 2 || cfg.Route.Rules[1]["outbound"] != "g1" || cfg.Route.Final != "direct" {
		t.Errorf("route = %+v", cfg.Route)
	}

	snap.Groups = append(snap.Groups, SnapGroup{ID: 3, Strategy: store.StrategyLoadBalance, Members: []uint{1}})
	if _, err := BuildSingBoxConfig(snap, "x", "y"); err == nil {
		t.Error("load-balance should be rejected")
	}
}

func TestDropUnconvertible(t *testing.T) {
	snap := &Snapshot{
		Nodes: []SnapNode{
			{ID: 1, Proxy: &parser.Proxy{Protocol: parser.ProtoTUIC, Server: "a", Port: 1, Config: map[string]any{"token": "t"}}},
			{ID: 2, Proxy: &parser.Proxy{Protocol: parser.ProtoSOCKS5, Server: "b", Port: 1, Config: map[string]any{}}},
		},
		Groups: []SnapGroup{
			{ID: 1, Strategy: store.StrategySelect, Members: []uint{1}},
			{ID: 2, Strategy: store.StrategySelect, Members: []uint{1, 2}, Selected: ptr(uint(1))},
		},
		Ports: []SnapPort{
			{ID: 1, Port: 1, Target: NodeTag(1)},
			{ID: 2, Port: 2, Target: GroupTag(1)},
			{ID: 3, Port: 3, Target: GroupTag(2)},
		},
	}
	out, states := filterUnavailableNodes(snap, map[uint]string{1: "节点无法加载"})
	if len(out.Nodes) != 1 || len(out.Groups) != 1 || out.Groups[0].Selected != nil || len(out.Ports) != 1 {
		t.Fatalf("out = %+v", out)
	}
	if states[1].State != PortError || states[2].State != PortError {
		t.Errorf("states = %+v", states)
	}
}

func TestCapabilities(t *testing.T) {
	sb := CapabilitiesOf(KindSingBox)
	if sb.SupportsProtocol(parser.ProtoSSR) || !sb.SupportsProtocol(parser.ProtoVLESS) {
		t.Error("sing-box protocol caps")
	}
	if eff, ok := sb.Strategy(store.StrategyFallback); !ok || eff != store.StrategyURLTest {
		t.Errorf("fallback → %s %v", eff, ok)
	}
	if _, ok := sb.Strategy(store.StrategyLoadBalance); ok {
		t.Error("load-balance should be unsupported")
	}
	if !CapabilitiesOf(KindMihomo).SupportsProtocol(parser.ProtoSSR) {
		t.Error("mihomo supports SSR")
	}
}

// 设置 BERTHPORT_TEST_SINGBOX=/path/to/sing-box 时运行真实进程测试
func TestSingBoxEndToEnd(t *testing.T) {
	path := os.Getenv("BERTHPORT_TEST_SINGBOX")
	if path == "" {
		t.Skip("BERTHPORT_TEST_SINGBOX not set")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer target.Close()
	up := &connectProxy{}
	upSrv := httptest.NewServer(up)
	defer upSrv.Close()
	host, port := hostPort(t, upSrv.URL)
	localPort := freePort(t)

	sb, err := NewSingBox(context.Background(), path, t.TempDir(), func(l, m string) { t.Log(l, m) })
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Stop()
	snap := &Snapshot{
		TestURL: target.URL,
		Nodes:   []SnapNode{{ID: 1, Proxy: &parser.Proxy{Protocol: parser.ProtoHTTP, Server: host, Port: port, Config: map[string]any{}}}},
		Groups:  []SnapGroup{{ID: 1, Strategy: store.StrategySelect, Members: []uint{1}}},
		Ports:   []SnapPort{{ID: 1, Port: localPort, Listen: "127.0.0.1", Target: GroupTag(1)}},
	}
	states, err := sb.Apply(context.Background(), snap)
	if err != nil {
		t.Fatal(err)
	}
	if states.Ports[1].State != PortRunning {
		t.Fatalf("state = %+v", states.Ports[1])
	}
	if code, body, err := getVia(t, localPort, "", "", target.URL); err != nil || code != 200 || body != "ok" {
		t.Fatalf("code=%d body=%q err=%v", code, body, err)
	}
	if up.hits.Load() == 0 {
		t.Error("request should go through upstream")
	}
	if d := sb.TestDelay(context.Background(), []uint{1}, target.URL, 3*time.Second); d[1] < 0 {
		t.Errorf("delay = %v", d)
	}
	if now, ok := sb.GroupNow(1); !ok || now != 1 {
		t.Errorf("GroupNow = %d %v", now, ok)
	}
}
