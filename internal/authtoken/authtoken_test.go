package authtoken

import (
	"bytes"
	"hqip/internal/config"
	"testing"
)

func TestMaterialExplicitReuseAndGenerate(t *testing.T) {
	sv := &config.ServerSettings{}
	if _, _, _, err := Material(sv, "short"); err == nil {
		t.Fatal("短令牌应被拒绝")
	}
	h1, s1, shown, err := Material(sv, "  secret-token  ")
	if err != nil || shown != "secret-token" {
		t.Fatalf("显式令牌解析异常：shown=%q err=%v", shown, err)
	}
	if !bytes.Equal(h1, HMACSHA(s1, "secret-token")) {
		t.Fatal("哈希与盐不匹配")
	}
	// 已保存的哈希/盐应被复用，且不返回明文。
	h2, s2, shown2, err := Material(sv, "")
	if err != nil || shown2 != "" || !bytes.Equal(h1, h2) || !bytes.Equal(s1, s2) {
		t.Fatalf("应复用已有哈希：shown=%q err=%v", shown2, err)
	}
	// 配置无哈希时自动生成并写回。
	fresh := &config.ServerSettings{}
	h3, s3, shown3, err := Material(fresh, "")
	if err != nil || shown3 == "" || len(h3) != 32 || len(s3) != 32 {
		t.Fatalf("自动生成失败：shown=%q err=%v", shown3, err)
	}
	if fresh.TokenHash == "" || fresh.TokenSalt == "" {
		t.Fatal("生成后应写回配置")
	}
}
