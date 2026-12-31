package app

import (
	"encoding/json"
	"hqip/internal/config"
	"hqip/internal/relay"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// newAPITestApp 在隔离配置目录下创建并启动本地管理服务，返回 App 与基地址。
func newAPITestApp(t *testing.T) (*App, string) {
	t.Helper()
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
	t.Cleanup(func() { a.Close() })
	return a, url
}

// apiDo 以本机管理接口的要求发送请求（非 GET 自动带 CSRF 令牌）。
func apiDo(t *testing.T, a *App, method, url, body string) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, url, rd)
	if method != http.MethodGet {
		req.Header.Set("X-HQ-Token", a.csrf)
	}
	rec := httptest.NewRecorder()
	a.http.Handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func decodeLimits(t *testing.T, body []byte) relayLimitsResponse {
	t.Helper()
	var resp relayLimitsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("解析限制响应失败：%v (%s)", err, string(body))
	}
	return resp
}

// TestRelayLimitsAPIReadUpdateReset 覆盖运行限制接口的读取、增量更新、严格校验、
// 持久化与恢复默认，以及更新后状态接口仍为平铺字段。
func TestRelayLimitsAPIReadUpdateReset(t *testing.T) {
	a, base := newAPITestApp(t)
	limitsURL := base + "api/relay/limits"

	code, body := apiDo(t, a, http.MethodGet, limitsURL, "")
	if code != http.StatusOK {
		t.Fatalf("GET 限制应返回 200，实际 %d：%s", code, body)
	}
	resp := decodeLimits(t, body)
	if resp.Limits != config.DefaultServerLimits() || resp.Defaults != config.DefaultServerLimits() {
		t.Fatalf("初始限制应等于默认值：%+v", resp)
	}
	if resp.Effective != nil || resp.Running || resp.RestartRequired {
		t.Fatalf("未运行时不应有生效值：%+v", resp)
	}
	if len(resp.Specs) != 9 || resp.Specs[0].Key != "maxClients" || resp.Specs[0].Min != 1 || resp.Specs[0].Max != 1024 {
		t.Fatalf("字段规格异常：%+v", resp.Specs)
	}

	// 增量更新：只改两项，其余保持原值。
	code, body = apiDo(t, a, http.MethodPost, limitsURL, `{"maxClients":32,"visitorIdleSec":120}`)
	if code != http.StatusOK {
		t.Fatalf("POST 更新应返回 200，实际 %d：%s", code, body)
	}
	resp = decodeLimits(t, body)
	want := config.DefaultServerLimits()
	want.MaxClients = 32
	want.VisitorIdleSec = 120
	if resp.Limits != want || resp.RestartRequired {
		t.Fatalf("更新结果不符：%+v", resp)
	}
	// 已持久化到配置文件。
	cfg, err := config.LoadFile(a.cfgPath)
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	if cfg.Server.ServerLimits != want {
		t.Fatalf("配置未持久化：%+v", cfg.Server.ServerLimits)
	}
	// /api/state 的 serverSettings 仍为平铺字段且值同步。
	stateJSON, err := json.Marshal(a.State())
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(stateJSON, &state); err != nil {
		t.Fatal(err)
	}
	ss, _ := state["serverSettings"].(map[string]any)
	if ss == nil {
		t.Fatalf("状态缺少 serverSettings：%s", string(stateJSON))
	}
	if v, ok := ss["maxClients"].(float64); !ok || int(v) != 32 {
		t.Fatalf("serverSettings.maxClients 应为 32：%v", ss["maxClients"])
	}
	if _, nested := ss["ServerLimits"]; nested {
		t.Fatalf("serverSettings 不应嵌套 ServerLimits：%s", string(stateJSON))
	}

	// 非法输入一律 400 且不修改配置。
	badCases := []struct {
		body string
		hint string
	}{
		{`{}`, "至少需要提供一项"},
		{`{"maxClients":0}`, "maxClients"},
		{`{"maxClients":1025}`, "1-1024"},
		{`{"maxClients":-1}`, "maxClients"},
		{`{"visitorIdleSec":9}`, "visitorIdleSec"},
		{`{"udpBurst":1000001}`, "udpBurst"},
		{`{"unknownKey":1}`, "未知限制项"},
		{`{"maxClients":"16"}`, "不合法"},
		{`{"maxClients":16} {"x":1}`, "不合法"},
	}
	for _, tc := range badCases {
		code, body = apiDo(t, a, http.MethodPost, limitsURL, tc.body)
		if code != http.StatusBadRequest {
			t.Fatalf("非法请求 %s 应返回 400，实际 %d：%s", tc.body, code, body)
		}
		if !strings.Contains(string(body), tc.hint) {
			t.Fatalf("非法请求 %s 的错误提示应包含 %q：%s", tc.body, tc.hint, body)
		}
	}
	cfg, err = config.LoadFile(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.ServerLimits != want {
		t.Fatalf("非法请求不应修改配置：%+v", cfg.Server.ServerLimits)
	}

	// 缺少 CSRF 令牌的写请求被拒绝。
	req := httptest.NewRequest(http.MethodPost, limitsURL, strings.NewReader(`{"maxClients":8}`))
	rec := httptest.NewRecorder()
	a.http.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("缺少 CSRF 令牌应返回 403，实际 %d", rec.Code)
	}

	// DELETE 恢复全部默认值。
	code, body = apiDo(t, a, http.MethodDelete, limitsURL, "")
	if code != http.StatusOK {
		t.Fatalf("DELETE 应返回 200，实际 %d：%s", code, body)
	}
	resp = decodeLimits(t, body)
	if resp.Limits != config.DefaultServerLimits() {
		t.Fatalf("DELETE 后应恢复默认值：%+v", resp.Limits)
	}
	cfg, err = config.LoadFile(a.cfgPath)
	if err != nil || cfg.Server.ServerLimits != config.DefaultServerLimits() {
		t.Fatalf("恢复默认未持久化：%+v err=%v", cfg, err)
	}
	// 未支持的方法返回 405。
	if code, _ := apiDo(t, a, http.MethodPut, limitsURL, `{"maxClients":1}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT 应返回 405，实际 %d", code)
	}
}

// TestRelayLimitsAPIRunningReportsEffectiveAndRestart 验证服务端运行中时接口返回
// 当前生效值（effective）并在配置与生效值不一致时标记 restartRequired。
func TestRelayLimitsAPIRunningReportsEffectiveAndRestart(t *testing.T) {
	a, base := newAPITestApp(t)
	limitsURL := base + "api/relay/limits"

	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost:  "127.0.0.1",
		ControlPort: 17020,
		DataPort:    17022,
		PublicIP:    "127.0.0.1",
		PortStart:   21000,
		PortEnd:     21010,
		IdentityDir: t.TempDir(),
		Limits:      relay.LimitsFromConfig(a.cfg.Server.ServerLimits),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	a.mu.Lock()
	a.rs = srv
	a.mu.Unlock()

	code, body := apiDo(t, a, http.MethodGet, limitsURL, "")
	if code != http.StatusOK {
		t.Fatalf("GET 应返回 200，实际 %d：%s", code, body)
	}
	resp := decodeLimits(t, body)
	if !resp.Running || resp.Effective == nil || *resp.Effective != resp.Limits || resp.RestartRequired {
		t.Fatalf("运行中初始状态异常：%+v", resp)
	}

	// 运行中修改配置：立即持久化，但生效值不变并提示需要重启。
	code, body = apiDo(t, a, http.MethodPost, limitsURL, `{"maxVisitorTCP":64}`)
	if code != http.StatusOK {
		t.Fatalf("运行中更新应返回 200，实际 %d：%s", code, body)
	}
	resp = decodeLimits(t, body)
	if resp.Limits.MaxVisitorTCP != 64 || resp.Effective == nil || resp.Effective.MaxVisitorTCP != config.DefaultMaxVisitorTCP {
		t.Fatalf("运行中生效值不应变化：%+v", resp)
	}
	if !resp.Running || !resp.RestartRequired {
		t.Fatalf("应标记 restartRequired：%+v", resp)
	}
}

// TestRelayHistoryAPI 覆盖历史查询的默认返回、limit 截断、空数据与参数校验。
func TestRelayHistoryAPI(t *testing.T) {
	a, base := newAPITestApp(t)
	histURL := base + "api/relay/history"

	// 空历史应返回空数组而不是 null。
	code, body := apiDo(t, a, http.MethodGet, histURL, "")
	if code != http.StatusOK {
		t.Fatalf("GET 历史应返回 200，实际 %d：%s", code, body)
	}
	if !strings.Contains(string(body), `"server":[]`) || !strings.Contains(string(body), `"client":[]`) {
		t.Fatalf("空历史应输出空数组：%s", body)
	}

	serverPts := []relay.HistoryPoint{
		{Time: 1, Conns: 1, Clients: 1, BytesIn: 100, BytesOut: 10},
		{Time: 4, Conns: 2, Clients: 1, BytesIn: 200, BytesOut: 20},
		{Time: 7, Conns: 3, Clients: 2, BytesIn: 300, BytesOut: 30},
		{Time: 10, Conns: 4, Clients: 2, BytesIn: 400, BytesOut: 40},
		{Time: 13, Conns: 5, Clients: 2, BytesIn: 500, BytesOut: 50},
	}
	clientPts := []relay.HistoryPoint{
		{Time: 1, Conns: 1, BytesIn: 10},
		{Time: 4, Conns: 1, BytesIn: 20},
		{Time: 7, Conns: 2, BytesIn: 30},
	}
	a.mu.Lock()
	a.serverSt.History = append([]relay.HistoryPoint(nil), serverPts...)
	a.clientSt.History = append([]relay.HistoryPoint(nil), clientPts...)
	a.mu.Unlock()

	code, body = apiDo(t, a, http.MethodGet, histURL, "")
	if code != http.StatusOK {
		t.Fatalf("GET 历史应返回 200，实际 %d：%s", code, body)
	}
	var resp relayHistoryResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.IntervalSeconds != 3 || resp.MaxPoints != relay.HistoryMax || relay.HistoryMax != 60 {
		t.Fatalf("历史元数据异常：%+v", resp)
	}
	if len(resp.Server) != 5 || len(resp.Client) != 3 {
		t.Fatalf("历史点数异常：server=%d client=%d", len(resp.Server), len(resp.Client))
	}
	if resp.Server[4] != serverPts[4] || resp.Client[2] != clientPts[2] {
		t.Fatalf("历史采样值不符：%+v / %+v", resp.Server, resp.Client)
	}

	// limit 返回最近的 N 个点。
	code, body = apiDo(t, a, http.MethodGet, histURL+"?limit=2", "")
	if code != http.StatusOK {
		t.Fatalf("limit=2 应返回 200，实际 %d：%s", code, body)
	}
	resp = relayHistoryResponse{}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Server) != 2 || resp.Server[0] != serverPts[3] || resp.Server[1] != serverPts[4] {
		t.Fatalf("limit 截断 server 异常：%+v", resp.Server)
	}
	if len(resp.Client) != 2 || resp.Client[0] != clientPts[1] || resp.Client[1] != clientPts[2] {
		t.Fatalf("limit 截断 client 异常：%+v", resp.Client)
	}

	for _, q := range []string{"limit=0", "limit=61", "limit=abc", "limit=-1"} {
		if code, _ := apiDo(t, a, http.MethodGet, histURL+"?"+q, ""); code != http.StatusBadRequest {
			t.Fatalf("%s 应返回 400，实际 %d", q, code)
		}
	}
	if code, _ := apiDo(t, a, http.MethodPost, histURL, `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 历史应返回 405，实际 %d", code)
	}
}
