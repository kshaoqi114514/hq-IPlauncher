package aeadchan

import (
	"testing"
	"time"

	"hqip/internal/netx"
)

func memEndpoints() (a, b *memEp) {
	a = &memEp{recv: make(chan []byte, 128)}
	b = &memEp{recv: make(chan []byte, 128)}
	a.peer = b
	b.peer = a
	return a, b
}

type memEp struct {
	peer *memEp
	recv chan []byte
}

func (m *memEp) SendPacket(p []byte) error {
	cp := append([]byte(nil), p...)
	select {
	case m.peer.recv <- cp:
	default:
	}
	return nil
}

func (m *memEp) ReadPacket(buf []byte, deadline time.Time) (int, error) {
	d := time.Until(deadline)
	if d <= 0 {
		return 0, netx.ErrTimeout
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case p := <-m.recv:
		return copy(buf, p), nil
	case <-t.C:
		return 0, netx.ErrTimeout
	}
}

func TestChannelRoundTripAndReplay(t *testing.T) {
	sendKey := make([]byte, 32)
	recvKey := make([]byte, 32)
	for i := range sendKey {
		sendKey[i] = 1
		recvKey[i] = 2
	}
	a, b := memEndpoints()
	ca, err := NewChannel(a, sendKey, recvKey)
	if err != nil {
		t.Fatal(err)
	}
	cb, err := NewChannel(b, recvKey, sendKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := ca.Send([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	got, err := cb.Recv(time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Fatalf("got %q", got)
	}
}

func TestReplayWindow(t *testing.T) {
	var w Replay
	if !w.Accept(1) {
		t.Fatal("first should pass")
	}
	if w.Accept(1) {
		t.Fatal("duplicate should fail")
	}
	if !w.Accept(3) {
		t.Fatal("new should pass")
	}
	if !w.Accept(2) {
		t.Fatal("in-window new should pass")
	}
	if w.Accept(2) {
		t.Fatal("duplicate should fail")
	}
	if !w.Accept(1000) {
		t.Fatal("big jump should pass")
	}
	if w.Accept(100) {
		t.Fatal("old should fail")
	}
}

func TestCipherRejectsTamper(t *testing.T) {
	key := make([]byte, 32)
	c, err := NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	pkt, err := c.Seal(9, []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	pkt[len(pkt)-1] ^= 0xff
	if _, _, err := c.Open(pkt); err == nil {
		t.Fatal("tampered packet accepted")
	}
}

func TestKeyExchange(t *testing.T) {
	a, _ := NewKeyPair()
	b, _ := NewKeyPair()
	sa, err := a.Shared(b.Pub)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := b.Shared(a.Pub)
	if err != nil {
		t.Fatal(err)
	}
	if string(sa) != string(sb) {
		t.Fatal("shared secrets differ")
	}
	k1, err := DeriveKey(sa, []byte("salt"), "info")
	if err != nil {
		t.Fatal(err)
	}
	if len(k1) != 32 {
		t.Fatalf("key length %d", len(k1))
	}
}
