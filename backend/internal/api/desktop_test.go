package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type fakeDesktop struct{ open, checked bool }

func (f *fakeDesktop) CanUpdate() bool { return true }

func (f *fakeDesktop) CheckForUpdates() error {
	f.checked = true
	return nil
}

func (f *fakeDesktop) OpenAtLogin() bool { return f.open }

func (f *fakeDesktop) SetOpenAtLogin(open bool) error {
	f.open = open
	return nil
}

// call 发送请求并返回状态码和 data 字段
func call(t *testing.T, method, url, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var out struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out.Data
}

func TestDesktopSkipsLoginAndManagesOpenAtLogin(t *testing.T) {
	desk := &fakeDesktop{}
	srv, svc, _ := newTestServer(t, desk)
	// 即使设置过管理员密码，桌面端也无需登录
	if err := svc.SetPassword("", "secret123"); err != nil {
		t.Fatal(err)
	}

	code, data := call(t, http.MethodGet, srv.URL+"/api/v1/auth/status", "")
	if code != http.StatusOK || data["desktop"] != true || data["logged_in"] != true {
		t.Fatalf("auth status = %d %v", code, data)
	}
	if code, _ := call(t, http.MethodGet, srv.URL+"/api/v1/nodes", ""); code != http.StatusOK {
		t.Errorf("nodes without login = %d", code)
	}

	code, data = call(t, http.MethodPut, srv.URL+"/api/v1/desktop/open-at-login", `{"enabled":true}`)
	if code != http.StatusOK || data["open_at_login"] != true || !desk.open {
		t.Fatalf("enable open at login = %d %v", code, data)
	}
	if _, data := call(t, http.MethodGet, srv.URL+"/api/v1/desktop", ""); data["open_at_login"] != true || data["can_update"] != true {
		t.Errorf("desktop info = %v", data)
	}
	if code, _ := call(t, http.MethodPost, srv.URL+"/api/v1/desktop/check-for-updates", ""); code != http.StatusOK || !desk.checked {
		t.Errorf("check for updates = %d, called = %v", code, desk.checked)
	}
}

func TestWebRequiresLoginAndHasNoDesktopAPI(t *testing.T) {
	srv, svc, _ := newTestServer(t, nil)
	if err := svc.SetPassword("", "secret123"); err != nil {
		t.Fatal(err)
	}
	if code, data := call(t, http.MethodGet, srv.URL+"/api/v1/auth/status", ""); data["desktop"] != false || data["logged_in"] != false {
		t.Errorf("auth status = %d %v", code, data)
	}
	if code, _ := call(t, http.MethodGet, srv.URL+"/api/v1/nodes", ""); code != http.StatusUnauthorized {
		t.Errorf("nodes without login = %d, want 401", code)
	}
	// 网页版没有桌面端接口（未登录先被拦截；登录与否都不应存在该路由）
	if code, _ := call(t, http.MethodGet, srv.URL+"/api/v1/desktop", ""); code == http.StatusOK {
		t.Error("web should not expose desktop API")
	}
}
