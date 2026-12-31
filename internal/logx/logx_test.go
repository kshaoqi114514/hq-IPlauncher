package logx

import (
	"os"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"token=abc123 next", "token=*** next"},
		{"password: hunter2, ok", "password: ***, ok"},
		{`{"token":"secret-value","name":"x"}`, `{"token":***,"name":"x"}`},
		{`{"Authorization": "Bearer abc.def"}`, `{"Authorization": ***}`},
		{"GET /x?token=abc&foo=1", "GET /x?token=***&foo=1"},
		{"psk='some psk' done", "psk=*** done"},
		{"plain message without secrets", "plain message without secrets"},
	}
	for _, tc := range cases {
		got := Redact(tc.in)
		if got != tc.want {
			t.Fatalf("Redact(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
	}
}

func TestRingAndClear(t *testing.T) {
	dir := t.TempDir()
	l := New(dir)
	defer l.Close()
	l.Infof("first")
	l.Warnf(`token=%s`, "topsecret")
	entries := l.Entries()
	if len(entries) != 2 {
		t.Fatalf("期望 2 条日志，实际 %d", len(entries))
	}
	if strings.Contains(entries[1].Msg, "topsecret") {
		t.Fatalf("日志未脱敏：%q", entries[1].Msg)
	}
	if err := l.Clear(); err != nil {
		t.Fatal(err)
	}
	if len(l.Entries()) != 0 {
		t.Fatal("Clear 后应无日志")
	}
}

func TestRotationKeepsLogging(t *testing.T) {
	l := New(t.TempDir())
	defer l.Close()
	// 先写入超过单文件上限的内容，下一次写日志会触发轮转。
	l.Infof("%s", strings.Repeat("a", maxLogBytes+16))
	l.Infof("after-rotate")
	if _, err := os.Stat(l.path + ".1"); err != nil {
		t.Fatalf("应生成轮转文件 .1：%v", err)
	}
	b, err := os.ReadFile(l.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "after-rotate") {
		t.Fatalf("轮转后新日志未写入新文件：%q", string(b))
	}
	if len(l.Entries()) < 2 {
		t.Fatalf("内存日志条数不足：%d", len(l.Entries()))
	}
}

func TestWriteFailureDegradesToMemory(t *testing.T) {
	l := New(t.TempDir())
	defer l.Close()
	// 用只读句柄替换可写句柄，稳定制造写入失败（跨平台都会返回错误）。
	ro, err := os.Open(l.path)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	if l.f != nil {
		_ = l.f.Close()
	}
	l.f = ro
	l.mu.Unlock()

	l.Infof("after-write-failure")

	l.mu.Lock()
	gotFile := l.f
	l.mu.Unlock()
	if gotFile != nil {
		t.Fatal("写入失败后应停用文件句柄，避免每条日志重复失败")
	}
	foundMsg, foundWarn := false, false
	for _, e := range l.Entries() {
		if strings.Contains(e.Msg, "after-write-failure") {
			foundMsg = true
		}
		if strings.Contains(e.Msg, "已停用文件日志") {
			foundWarn = true
		}
	}
	if !foundMsg || !foundWarn {
		t.Fatalf("写入失败后内存日志应保留业务日志并记录降级告警：%+v", l.Entries())
	}
}
