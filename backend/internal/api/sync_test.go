package api

import (
	"net/http"
	"testing"
)

func TestConfigSyncRequiresManagementAccess(t *testing.T) {
	srv, svc, _ := newTestServer(t, nil)
	if err := svc.SetPassword("", "secret123"); err != nil {
		t.Fatal(err)
	}
	for _, methodPath := range [][2]string{{"GET", ""}, {"GET", "/history"}, {"POST", "/test"}, {"PUT", "/config"}, {"POST", "/backup"}, {"POST", "/run"}, {"DELETE", "/history/any"}} {
		if code, _ := call(t, methodPath[0], srv.URL+"/api/v1/sync"+methodPath[1], `{}`); code != http.StatusUnauthorized {
			t.Fatalf("%v returned %d", methodPath, code)
		}
	}
}
