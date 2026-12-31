package app

import (
	"hqip/internal/relay"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// TestHostHeaderAndTokenHygiene 校验本机管理界面的基础安全约束：
// 非本机 Host（DNS rebinding）被拒绝；状态快照中嵌套的服务端状态不回显明文令牌。
func TestHostHeaderAndTokenHygiene(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", tmp)

	a, err := New(fstest.MapFS{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	url, err := a.StartUI()
	if err != nil {
		t.Fatalf("StartUI: %v", err)
	}
	defer a.Close()
	if !strings.HasPrefix(url, "http://") {
		t.Fatalf("StartUI 返回异常地址：%q", url)
	}

	// 合法 Host 可访问状态接口
	req := httptest.NewRequest(http.MethodGet, url+"api/state", nil)
	rec := httptest.NewRecorder()
	a.http.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("合法 Host 应返回 200，实际 %d", rec.Code)
	}

	// 恶意 Host 一律拒绝
	for _, host := range []string{"evil.example", "evil.example:80", "localhost", "127.0.0.1:1"} {
		req := httptest.NewRequest(http.MethodGet, url+"api/state", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		a.http.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("Host=%q 应被拒绝，实际 %d", host, rec.Code)
		}
		_, _ = io.Copy(io.Discard, rec.Body)
	}

	// 嵌套 RelayServer 不应携带明文令牌
	a.mu.Lock()
	a.serverSt = relay.ServerStatus{Running: true, Token: "plain-server-token"}
	a.mu.Unlock()
	if got := a.State().RelayServer.Token; got != "" {
		t.Fatalf("State.RelayServer.Token 不应暴露明文：%q", got)
	}
}
