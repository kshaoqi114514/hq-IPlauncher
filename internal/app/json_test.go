package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestWriteJSONEncodeErrorReturns500 验证响应序列化失败时返回 500 与合法 JSON 错误体，
// 而不是 200 + 半截/空响应体。
func TestWriteJSONEncodeErrorReturns500(t *testing.T) {
	rec := httptest.NewRecorder()
	// chan 无法被 encoding/json 序列化，用来稳定触发编码失败。
	writeJSON(rec, http.StatusOK, map[string]any{"bad": make(chan int)})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("编码失败应返回 500，实际 %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("错误响应体应为合法 JSON：%v (%q)", err, rec.Body.String())
	}
	if body["error"] == "" {
		t.Fatalf("错误响应缺少 error 字段：%q", rec.Body.String())
	}
}

// TestWriteJSONNormalPath 验证正常路径按传入状态码输出完整 JSON。
func TestWriteJSONNormalPath(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusCreated, map[string]any{"ok": true})
	if rec.Code != http.StatusCreated {
		t.Fatalf("状态码应为 201，实际 %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type 异常：%q", ct)
	}
	var body map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body["ok"] {
		t.Fatalf("响应体异常：%q (%v)", rec.Body.String(), err)
	}
}

// TestDecodeBodyRejectsTrailingJSON 验证请求体在合法 JSON 之后追加额外内容会被拒绝。
func TestDecodeBodyRejectsTrailingJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"mode":"p2p"} {"extra":1}`))
	rec := httptest.NewRecorder()
	var v struct {
		Mode string `json:"mode"`
	}
	if err := decodeBody(rec, req, &v); err == nil {
		t.Fatal("尾随 JSON 应被拒绝")
	}
}
