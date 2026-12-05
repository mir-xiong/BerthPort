package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/hub/executor"

	"berthport/internal/parser"
	"berthport/internal/store"
)

// 覆盖 11 种协议和各种传输方式的分享链接
func sampleLinks() []string {
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	vmess, _ := json.Marshal(map[string]any{
		"v": "2", "ps": "vm", "add": "v.com", "port": "443", "id": "11111111-2222-3333-4444-555555555555",
		"aid": 0, "net": "ws", "host": "cdn.com", "path": "/ray", "tls": "tls", "sni": "v.com",
	})
	ssr := "ssr://" + b64("1.2.3.4:8989:auth_aes128_md5:aes-128-ctr:tls1.2_ticket_auth:"+b64("pw")+"/?obfsparam="+b64("o.com")+"&remarks="+b64("ssr"))
	return []string{
		"ss://" + b64("aes-256-gcm:pass") + "@1.2.3.4:8388#ss",
		"ss://2022-blake3-aes-128-gcm:AAAAAAAAAAAAAAAAAAAAAA%3D%3D@a.com:443#ss2022",
		"ss://" + b64("aes-128-gcm:p") + "@h.com:8388/?plugin=obfs-local;obfs=http;obfs-host=bing.com#obfs",
		"ss://" + b64("aes-128-gcm:p") + "@h.com:443/?plugin=v2ray-plugin%3Bmode%3Dwebsocket%3Bhost%3Dcdn.com%3Bpath%3D%2Fws%3Btls#v2",
		ssr,
		"vmess://" + base64.StdEncoding.EncodeToString(vmess),
		"vless://11111111-2222-3333-4444-555555555555@r.com:443?security=reality&sni=www.apple.com&fp=chrome&pbk=SGVsbG9Xb3JsZEhlbGxvV29ybGRIZWxsb1dvcmxkSGU&sid=ab12&flow=xtls-rprx-vision#reality",
		"vless://11111111-2222-3333-4444-555555555555@g.com:443?security=tls&type=grpc&serviceName=svc#grpc",
		"vless://11111111-2222-3333-4444-555555555555@u.com:80?type=httpupgrade&path=%2Fup&host=cdn.com#hu",
		"vless://11111111-2222-3333-4444-555555555555@h2.com:443?security=tls&type=h2&path=%2Fh2&host=a.com#h2",
		"trojan://pw@t.com:443?type=ws&path=%2Fws&host=cdn.com&sni=t.com#trojan-ws",
		"hysteria://h1.com:443?protocol=udp&auth=abc&peer=s.com&upmbps=50&downmbps=100&obfsParam=ob#h1",
		"hysteria2://pw@h2.com:443,20000-30000/?sni=s.com&obfs=salamander&obfs-password=op#hy2",
		"tuic://11111111-2222-3333-4444-555555555555:pw@tuic.com:443?congestion_control=bbr&udp_relay_mode=native&alpn=h3&sni=s.com#tuic",
		"anytls://pw@any.com:443?sni=s.com&insecure=1#anytls",
		"socks5://u:p@1.2.3.4:1080#s5",
		"https://u:p@h.com:443?sni=s.com&allowInsecure=1#https",
		"http://h.com:8080#http",
	}
}

func sampleSnapshot(t *testing.T) *Snapshot {
	t.Helper()
	snap := &Snapshot{TestURL: "http://www.gstatic.com/generate_204"}
	for i, link := range sampleLinks() {
		p, err := parser.ParseURI(link)
		if err != nil {
			t.Fatalf("%s: %v", link, err)
		}
		snap.Nodes = append(snap.Nodes, SnapNode{ID: uint(i + 1), Proxy: p})
	}
	return snap
}

func TestMihomoDialerRequiresUniqueUpstreamInSubscription(t *testing.T) {
	node := func(id, sub uint, name string) SnapNode {
		return SnapNode{ID: id, SubscriptionID: sub, Proxy: &parser.Proxy{
			Name: name, Protocol: parser.ProtoHTTP, Server: "127.0.0.1", Port: 8080, Config: map[string]any{},
		}}
	}
	// 上游原名恰好等于另一订阅的内核标签，也不能误用该节点。
	snap := &Snapshot{Nodes: []SnapNode{node(1, 1, "exit"), node(2, 2, "other")}}
	snap.Nodes[0].Proxy.Config["dialer-proxy"] = "n2"
	if _, err := BuildMihomoConfig(snap); err == nil || !strings.Contains(err.Error(), "没有可用的上游") {
		t.Fatalf("missing upstream: %v", err)
	}
	snap.Nodes = append(snap.Nodes, node(3, 1, "n2"), node(4, 1, "n2"))
	if _, err := BuildMihomoConfig(snap); err == nil || !strings.Contains(err.Error(), "同名") {
		t.Fatalf("ambiguous upstream: %v", err)
	}
}

// 第 2 阶段遗留验证：解析器输出的字段名能被 mihomo 正确解析
func TestMihomoParsesAllProtocols(t *testing.T) {
	snap := sampleSnapshot(t)
	snap.Groups = []SnapGroup{
		{ID: 1, Strategy: store.StrategySelect, Members: []uint{1, 2}},
		{ID: 2, Strategy: store.StrategyURLTest, Members: []uint{3, 4}, IntervalSec: 300, ToleranceMs: 50},
		{ID: 3, Strategy: store.StrategyFallback, Members: []uint{5, 6}, IntervalSec: 300},
		{ID: 4, Strategy: store.StrategyLoadBalance, Members: []uint{7, 8}, IntervalSec: 300, LBStrategy: "round-robin"},
	}
	snap.Ports = []SnapPort{{ID: 1, Port: 39001, Listen: "127.0.0.1", Target: GroupTag(1), Username: "u", Password: "p", UDP: true}}

	buf, err := BuildMihomoConfig(snap)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(buf)
	if err != nil {
		t.Fatalf("mihomo rejected config: %v\n%s", err, buf)
	}
	for _, n := range snap.Nodes {
		p, ok := cfg.Proxies[NodeTag(n.ID)]
		if !ok {
			t.Errorf("%s (%s) missing in mihomo proxies", n.Proxy.Name, n.Proxy.Protocol)
			continue
		}
		if got := p.Type().String(); !sameType(got, n.Proxy.Protocol) {
			t.Errorf("%s: mihomo type %s, want %s", n.Proxy.Name, got, n.Proxy.Protocol)
		}
	}
	if _, ok := cfg.Listeners[PortTag(39001)]; !ok {
		t.Error("listener missing")
	}
}

func sameType(mihomoType, protocol string) bool {
	m := map[string]string{
		"Shadowsocks": parser.ProtoSS, "ShadowsocksR": parser.ProtoSSR, "Vmess": parser.ProtoVMess,
		"Vless": parser.ProtoVLESS, "Trojan": parser.ProtoTrojan, "Hysteria": parser.ProtoHysteria,
		"Hysteria2": parser.ProtoHysteria2, "Tuic": parser.ProtoTUIC, "AnyTLS": parser.ProtoAnyTLS,
		"Socks5": parser.ProtoSOCKS5, "Http": parser.ProtoHTTP,
	}
	return m[mihomoType] == protocol
}

// ---------- 端到端：本地端口 → mihomo → 上游 HTTP 代理 → 目标网站 ----------

// connectProxy 一个最小的 HTTP CONNECT 代理，统计经过它的连接数
type connectProxy struct {
	hits atomic.Int32
}

func (p *connectProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
		return
	}
	p.hits.Add(1)
	upstream, err := net.Dial("tcp", r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, _ := w.(http.Hijacker)
	conn, _, err := hj.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go func() { io.Copy(upstream, conn); upstream.Close() }()
	io.Copy(conn, upstream)
	conn.Close()
}

func hostPort(t *testing.T, rawURL string) (string, int) {
	u, _ := url.Parse(rawURL)
	port, _ := strconv.Atoi(u.Port())
	return u.Hostname(), port
}

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func getVia(t *testing.T, port int, user, pass, target string) (int, string, error) {
	t.Helper()
	proxy := &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(port)}
	if user != "" {
		proxy.User = url.UserPassword(user, pass)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	resp, err := client.Get(target)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), nil
}

func TestMihomoEndToEnd(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello from target"))
	}))
	defer target.Close()
	upA, upB := &connectProxy{}, &connectProxy{}
	srvA, srvB := httptest.NewServer(upA), httptest.NewServer(upB)
	defer srvA.Close()
	defer srvB.Close()

	hostA, portA := hostPort(t, srvA.URL)
	hostB, portB := hostPort(t, srvB.URL)
	nodePort, groupPort, authPort := freePort(t), freePort(t), freePort(t)

	snap := &Snapshot{
		TestURL: target.URL,
		Nodes: []SnapNode{
			{ID: 1, Proxy: &parser.Proxy{Name: "A", Protocol: parser.ProtoHTTP, Server: hostA, Port: portA, Config: map[string]any{}}},
			{ID: 2, Proxy: &parser.Proxy{Name: "B", Protocol: parser.ProtoHTTP, Server: hostB, Port: portB, Config: map[string]any{}}},
		},
		Groups: []SnapGroup{{ID: 1, Strategy: store.StrategySelect, Members: []uint{1, 2}, Selected: ptr(uint(2))}},
		Ports: []SnapPort{
			{ID: 1, Port: nodePort, Listen: "127.0.0.1", Target: NodeTag(1), UDP: true},
			{ID: 2, Port: groupPort, Listen: "127.0.0.1", Target: GroupTag(1), UDP: true},
			{ID: 3, Port: authPort, Listen: "127.0.0.1", Target: NodeTag(1), Username: "user", Password: "secret"},
		},
		LogLevel: "warning",
	}

	m := NewMihomo(t.TempDir(), nil)
	defer m.Stop()
	states, err := m.Apply(context.Background(), snap)
	if err != nil {
		t.Fatal(err)
	}
	for id, st := range states.Ports {
		if st.State != PortRunning {
			t.Fatalf("port %d: %+v", id, st)
		}
	}

	// 节点端口 → A
	code, body, err := getVia(t, nodePort, "", "", target.URL)
	if err != nil || code != 200 || body != "hello from target" {
		t.Fatalf("node port: code=%d body=%q err=%v", code, body, err)
	}
	if upA.hits.Load() != 1 || upB.hits.Load() != 0 {
		t.Fatalf("hits A=%d B=%d", upA.hits.Load(), upB.hits.Load())
	}

	// 分组端口：恢复了选中的 B
	if _, _, err := getVia(t, groupPort, "", "", target.URL); err != nil {
		t.Fatal(err)
	}
	if upB.hits.Load() != 1 {
		t.Fatalf("group should use selected B, hits B=%d", upB.hits.Load())
	}
	if now, ok := m.GroupNow(1); !ok || now != 2 {
		t.Errorf("GroupNow = %d %v", now, ok)
	}

	// 切换到 A，立即生效
	if err := m.SelectGroupNode(1, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := getVia(t, groupPort, "", "", target.URL); err != nil {
		t.Fatal(err)
	}
	if upA.hits.Load() != 2 {
		t.Fatalf("after switch hits A=%d", upA.hits.Load())
	}

	// 认证：本机连接同样需要用户名密码
	if code, _, err := getVia(t, authPort, "", "", target.URL); err == nil && code == 200 {
		t.Fatal("auth port should reject anonymous request")
	}
	if code, _, err := getVia(t, authPort, "user", "secret", target.URL); err != nil || code != 200 {
		t.Fatalf("auth port with credentials: code=%d err=%v", code, err)
	}

	// 延迟测试
	delays := m.TestDelay(context.Background(), []uint{1, 2, 99}, target.URL, 3*time.Second)
	if delays[1] < 0 || delays[2] < 0 || delays[99] != -1 {
		t.Errorf("delays = %v", delays)
	}

	// 热加载：删除节点端口，新增一个端口；分组端口不受影响
	newPort := freePort(t)
	snap.Ports = []SnapPort{snap.Ports[1], {ID: 4, Port: newPort, Listen: "127.0.0.1", Target: NodeTag(2)}}
	if _, err := m.Apply(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	if _, _, err := getVia(t, nodePort, "", "", target.URL); err == nil {
		t.Error("removed port should be closed")
	}
	if code, _, err := getVia(t, newPort, "", "", target.URL); err != nil || code != 200 {
		t.Fatalf("new port: %d %v", code, err)
	}

	// 端口被占用时只影响该端口
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port
	snap.Ports = append(snap.Ports, SnapPort{ID: 5, Port: busyPort, Listen: "127.0.0.1", Target: NodeTag(1)})
	states, err = m.Apply(context.Background(), snap)
	if err != nil {
		t.Fatal(err)
	}
	if states.Ports[5].State != PortError || states.Ports[4].State != PortRunning {
		t.Errorf("states = %+v", states)
	}

	// 停止后端口全部释放
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := getVia(t, groupPort, "", "", target.URL); err == nil {
		t.Error("port should be closed after Stop")
	}
}

func ptr[T any](v T) *T { return &v }
