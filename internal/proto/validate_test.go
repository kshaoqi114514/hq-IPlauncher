package proto

import (
	"strings"
	"testing"
)

func TestValidHost(t *testing.T) {
	valid := []string{
		"127.0.0.1", "10.0.0.9", "::1", "fe80::1%eth0",
		"localhost", "example.com", "sub-domain.example.com", "example.com.",
		"my_service-1", "a.b",
	}
	for _, h := range valid {
		if !ValidHost(h) {
			t.Fatalf("合法主机 %q 被拒绝", h)
		}
	}
	invalid := []string{
		"", "a..b", "-foo", "foo-", ".foo", "http://example.com", "a/b",
		"a b", "a:b", "中文.com", "a@b", strings.Repeat("a", 64) + ".com",
		strings.Repeat("a", 254),
	}
	for _, h := range invalid {
		if ValidHost(h) {
			t.Fatalf("非法主机 %q 应被拒绝", h)
		}
	}
}

func TestValidTunnelID(t *testing.T) {
	valid := []string{"a", "tunnel-1", "A_b-9", strings.Repeat("x", 32)}
	for _, id := range valid {
		if !ValidTunnelID(id) {
			t.Fatalf("合法隧道 ID %q 被拒绝", id)
		}
	}
	invalid := []string{"", "a b", "a\tb", "a\nb", "../x", "中文", strings.Repeat("x", 33)}
	for _, id := range invalid {
		if ValidTunnelID(id) {
			t.Fatalf("非法隧道 ID %q 应被拒绝", id)
		}
	}
}
