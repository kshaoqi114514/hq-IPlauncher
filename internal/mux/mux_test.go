package mux

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestStreamRoundTrip(t *testing.T) {
	ca, cb := net.Pipe()
	client := NewClient(ca)
	server := NewServer(cb)
	defer client.Close()
	defer server.Close()

	done := make(chan struct{})
	go func() {
		st, err := server.Accept()
		if err != nil {
			close(done)
			return
		}
		buf := make([]byte, 5)
		if _, err := io.ReadFull(st, buf); err == nil {
			_, _ = st.Write([]byte("world"))
		}
		_ = st.Close()
		close(done)
	}()
	st, err := client.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := st.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(st, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "world" {
		t.Fatalf("got %q", buf)
	}
	<-done
}

func TestDatagram(t *testing.T) {
	ca, cb := net.Pipe()
	client := NewClient(ca)
	server := NewServer(cb)
	defer client.Close()
	defer server.Close()
	if err := client.SendDatagram(3, []byte("dgram")); err != nil {
		t.Fatal(err)
	}
	d, err := server.RecvDatagram(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != 3 || string(d.Payload) != "dgram" {
		t.Fatalf("unexpected datagram %+v", d)
	}
}

func TestBadFrameCloses(t *testing.T) {
	ca, cb := net.Pipe()
	client := NewClient(ca)
	defer client.Close()
	// 发送非法帧类型
	_, _ = cb.Write([]byte{99, 0, 0, 0, 1, 0, 0, 0})
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("connection should be closed on bad frame")
	}
	_ = cb.Close()
}
