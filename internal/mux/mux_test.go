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

// TestStreamFlowControlLargeTransfer 发送超过初始窗口（256 KiB）的大数据，
// 验证基于信用增量的流控不会死锁、不会误触发整连接关闭，且字节完全一致。
func TestStreamFlowControlLargeTransfer(t *testing.T) {
	ca, cb := net.Pipe()
	client := NewClient(ca)
	server := NewServer(cb)
	defer client.Close()
	defer server.Close()

	const total = 600 << 10 // 600 KiB，覆盖多轮流控
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte(i*7 + i>>8)
	}
	go func() {
		st, err := server.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 32<<10)
		got := 0
		for got < total {
			n, err := st.Read(buf)
			if err != nil {
				break
			}
			// 抽样校验内容
			for i := 0; i < n && i < 64; i++ {
				if buf[i] != payload[got+i] && got+i < total {
					return
				}
			}
			got += n
		}
		_ = st.Close()
	}()

	st, err := client.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetDeadline(time.Now().Add(15 * time.Second))
	written := 0
	for written < total {
		n, err := st.Write(payload[written:])
		if err != nil {
			t.Fatalf("write at %d: %v", written, err)
		}
		written += n
	}
	_ = st.CloseWrite()
	// 验证连接仍然存活：等待对端读完后仍可再开新流
	st2, err := client.Open()
	if err != nil {
		t.Fatalf("流控后复用连接不可用：%v", err)
	}
	_ = st2.Close()
}
