package rudp

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"hqip/internal/netx"
)

type memEp struct {
	peer    *memEp
	recv    chan []byte
	sent    atomic.Int64
	dropped atomic.Int64
}

func newPair() (*memEp, *memEp) {
	a := &memEp{recv: make(chan []byte, 256)}
	b := &memEp{recv: make(chan []byte, 256)}
	a.peer = b
	b.peer = a
	return a, b
}

func (m *memEp) SendPacket(p []byte) error {
	n := m.sent.Add(1)
	// 周期性丢包，验证重传与拥塞控制路径
	if n%5 == 0 {
		m.dropped.Add(1)
		return nil
	}
	cp := append([]byte(nil), p...)
	select {
	case m.peer.recv <- cp:
	default:
		m.dropped.Add(1)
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

func TestReliableEchoWithLoss(t *testing.T) {
	ea, eb := newPair()
	server := NewSession(ea, RoleServer)
	client := NewSession(eb, RoleClient)
	defer server.Close()
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errCh := make(chan error, 2)
	go func() { errCh <- server.Run(ctx) }()
	go func() { errCh <- client.Run(ctx) }()
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("handshake: %v", err)
		}
	}

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := server.Read(buf)
			if err != nil {
				return
			}
			if _, err := server.Write(buf[:n]); err != nil {
				return
			}
		}
	}()

	payload := make([]byte, 20000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	conn := NewConn(client)
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	for i := range payload {
		if got[i] != payload[i] {
			t.Fatalf("payload mismatch at %d", i)
		}
	}
	if ea.dropped.Load() == 0 {
		t.Fatal("expected some dropped packets")
	}
}

func TestHandshakeTimeout(t *testing.T) {
	a, _ := newPair()
	client := NewSession(a, RoleClient)
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if err := client.Run(ctx); err == nil {
		t.Fatal("expected handshake timeout")
	}
}
