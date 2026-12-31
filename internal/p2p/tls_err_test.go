package p2p

import (
	"errors"
	"hqip/internal/tlsutil"
	"net"
	"testing"
	"time"
)

// TestTLSClientPinMismatchDetectable 验证 tlsClient 包装后的握手错误仍保留错误链：
// 上层 handshakeTCP 依赖 errors.Is(err, tlsutil.ErrPinMismatch) 把指纹不匹配置为
// ErrFingerprintMismatch，而不是匹配中文错误文案。
func TestTLSClientPinMismatchDetectable(t *testing.T) {
	srv, err := tlsutil.NewIdentity("server")
	if err != nil {
		t.Fatal(err)
	}
	cli, err := tlsutil.NewIdentity("client")
	if err != nil {
		t.Fatal(err)
	}
	other, err := tlsutil.NewIdentity("other")
	if err != nil {
		t.Fatal(err)
	}
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	_ = ca.SetDeadline(time.Now().Add(5 * time.Second))
	_ = cb.SetDeadline(time.Now().Add(5 * time.Second))
	go func() {
		tc, err := tlsServer(ca, srv, cli.Fingerprint)
		if err == nil {
			_ = tc.Close()
		}
	}()
	tc, err := tlsClient(cb, cli, other.Fingerprint)
	if err == nil {
		_ = tc.Close()
		t.Fatal("预期证书指纹不匹配时握手失败")
	}
	if !errors.Is(err, tlsutil.ErrPinMismatch) {
		t.Fatalf("握手错误应保留 ErrPinMismatch 错误链，实际：%v", err)
	}
}
