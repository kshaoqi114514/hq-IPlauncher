package tlsutil

import (
	"crypto/tls"
	"errors"
	"net"
	"testing"
	"time"
)

func TestMutualTLS13WithPinning(t *testing.T) {
	a, err := NewIdentity("server")
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewIdentity("client")
	if err != nil {
		t.Fatal(err)
	}
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	errCh := make(chan error, 1)
	go func() {
		tc := tls.Server(ca, ServerConfig(a, b.Fingerprint, nil))
		_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
		errCh <- tc.Handshake()
	}()
	tc := tls.Client(cb, ClientConfig(b, a.Fingerprint, nil))
	_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
	if err := tc.Handshake(); err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("server handshake: %v", err)
	}
	if got := tc.ConnectionState().Version; got != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got %x", got)
	}
}

func TestPinMismatchRejected(t *testing.T) {
	a, _ := NewIdentity("server")
	b, _ := NewIdentity("client")
	wrong, _ := NewIdentity("attacker")
	ca, cb := net.Pipe()
	defer ca.Close()
	defer cb.Close()
	go func() {
		tc := tls.Server(ca, ServerConfig(a, b.Fingerprint, nil))
		_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
		_ = tc.Handshake()
	}()
	tc := tls.Client(cb, ClientConfig(b, wrong.Fingerprint, nil))
	_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
	err := tc.Handshake()
	if err == nil {
		t.Fatal("expected pin mismatch error")
	}
	// 指纹不匹配必须能以哨兵错误识别，不依赖错误文案。
	if !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("expected ErrPinMismatch, got %v", err)
	}
}

func TestSASSymmetric(t *testing.T) {
	psk := []byte("0123456789abcdef0123456789abcdef")
	a, _ := NewIdentity("a")
	b, _ := NewIdentity("b")
	s1 := SAS(psk, a.Fingerprint, b.Fingerprint)
	s2 := SAS(psk, b.Fingerprint, a.Fingerprint)
	if s1 != s2 {
		t.Fatalf("SAS mismatch: %s vs %s", s1, s2)
	}
	if len(s1) != 6 {
		t.Fatalf("SAS length: %s", s1)
	}
	other := SAS([]byte("ffffffffffffffffffffffffffffffff"), a.Fingerprint, b.Fingerprint)
	if other == s1 {
		t.Fatal("SAS should depend on PSK")
	}
}

func TestParsePin(t *testing.T) {
	id, _ := NewIdentity("x")
	pin, err := ParsePin(id.FPHex())
	if err != nil || pin != id.Fingerprint {
		t.Fatalf("parse pin failed: %v", err)
	}
	if _, err := ParsePin("zz"); err == nil {
		t.Fatal("expected error")
	}
}
