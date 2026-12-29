package p2p

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"hqip/internal/proto"
)

// TestLocalUDPTransport 删除连接码中的 TCP 候选，强制走 UDP 打洞 +
// 自研可靠 UDP + TLS + 多路复用，验证 TCP 业务可经 UDP 通道承载。
func TestLocalUDPTransport(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	servicePort := ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()

	bogusSTUN := []string{"127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	share, err := StartShare(ctx, ShareConfig{
		LocalHost: "127.0.0.1",
		LocalPort: servicePort,
		Proto:     "tcp",
		STUN:      bogusSTUN,
	})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	defer share.Stop()

	code, err := proto.DecodeCode(share.Code())
	if err != nil {
		t.Fatal(err)
	}
	var udpOnly []proto.Candidate
	for _, c := range code.Cand {
		if c.Net == "udp" {
			udpOnly = append(udpOnly, c)
		}
	}
	if len(udpOnly) == 0 {
		t.Fatal("没有 UDP 候选地址")
	}
	code.Cand = udpOnly
	encoded, err := code.Encode()
	if err != nil {
		t.Fatal(err)
	}

	listenPort := freeLocalPort(t)
	access, err := ConnectAccess(ctx, AccessConfig{
		Code:       encoded,
		ListenHost: "127.0.0.1",
		ListenPort: listenPort,
		STUN:       bogusSTUN,
	})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer access.Close()

	deadline := time.Now().Add(30 * time.Second)
	for access.Status().Phase != PhaseConnected {
		if time.Now().After(deadline) {
			t.Fatalf("UDP 打洞未完成：%+v", access.Status())
		}
		if access.Status().Phase == PhaseError {
			t.Fatalf("UDP 打洞失败：%+v", access.Status())
		}
		time.Sleep(100 * time.Millisecond)
	}
	st := access.Status()
	if st.Path != "UDP 打洞" {
		t.Fatalf("期望 UDP 打洞路径，实际 %s", st.Path)
	}
	t.Logf("路径=%s 校验码=%s 轮次=%d", st.Path, st.SAS, st.Rounds)

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	payload := []byte("tcp-over-rudp-echo")
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if string(buf) != string(payload) {
		t.Fatalf("内容不一致：%q", buf)
	}
}
