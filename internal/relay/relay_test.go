package relay_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"hqip/internal/config"
	"hqip/internal/relay"
)

func freePortBoth(t *testing.T) int {
	t.Helper()
	for i := 0; i < 50; i++ {
		uc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			continue
		}
		p := uc.LocalAddr().(*net.UDPAddr).Port
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		_ = uc.Close()
		if err == nil {
			_ = ln.Close()
			return p
		}
	}
	t.Fatal("无法找到空闲端口")
	return 0
}

func freePortTCP(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

func startEcho(t *testing.T) (int, func()) {
	t.Helper()
	for i := 0; i < 40; i++ {
		uc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		port := uc.LocalAddr().(*net.UDPAddr).Port
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			_ = uc.Close()
			continue
		}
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
		go func() {
			buf := make([]byte, 65535)
			for {
				n, addr, err := uc.ReadFromUDP(buf)
				if err != nil {
					return
				}
				_, _ = uc.WriteToUDP(buf[:n], addr)
			}
		}()
		return port, func() {
			_ = ln.Close()
			_ = uc.Close()
		}
	}
	t.Fatal("无法创建回显服务")
	return 0, nil
}

func TestRelayTCPAndUDP(t *testing.T) {
	localPort, cleanup := startEcho(t)
	defer cleanup()

	ctrl := freePortTCP(t)
	data := freePortBoth(t)
	pub := freePortBoth(t)

	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost:  "127.0.0.1",
		ControlPort: ctrl,
		DataPort:    data,
		PublicIP:    "127.0.0.1",
		Token:       "test-token-123",
		PortStart:   pub,
		PortEnd:     pub,
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()
	select {
	case <-srv.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("服务端未就绪")
	}
	defer srv.Close()

	cli, err := relay.NewClient(relay.ClientConfig{
		ServerAddr:  "127.0.0.1",
		ControlPort: ctrl,
		Token:       "test-token-123",
		Tunnels: []config.Tunnel{{
			ID: "t1", Name: "测试隧道", Proto: "both", PortMode: "single",
			Port: localPort, PortStart: localPort, PortEnd: localPort,
			LocalHost: "127.0.0.1", RemoteStart: pub, RemoteEnd: pub, Enabled: true,
		}},
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	go cli.Run(ctx)
	defer cli.Stop()

	deadline := time.Now().Add(8 * time.Second)
	for cli.Status().Phase != "connected" {
		if time.Now().After(deadline) {
			t.Fatalf("客户端未连接：%+v", cli.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", pub), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	payload := []byte("hello-tcp-relay")
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("TCP 读取失败：%v", err)
	}
	if string(buf) != string(payload) {
		t.Fatalf("TCP 回显不一致：%q", buf)
	}

	ua, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("127.0.0.1:%d", pub))
	if err != nil {
		t.Fatal(err)
	}
	uc, err := net.DialUDP("udp4", nil, ua)
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	ok := false
	for i := 0; i < 10; i++ {
		_ = uc.SetDeadline(time.Now().Add(700 * time.Millisecond))
		_, _ = uc.Write([]byte("ping-udp"))
		b := make([]byte, 64)
		n, err := uc.Read(b)
		if err == nil && string(b[:n]) == "ping-udp" {
			ok = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !ok {
		t.Fatal("UDP 中转失败")
	}
}

func TestRelayRejectsBadToken(t *testing.T) {
	ctrl := freePortTCP(t)
	data := freePortBoth(t)
	pub := freePortBoth(t)
	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost: "127.0.0.1", ControlPort: ctrl, DataPort: data, PublicIP: "127.0.0.1",
		Token: "correct-token-1", PortStart: pub, PortEnd: pub, IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()
	select {
	case <-srv.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("服务端未就绪")
	}
	defer srv.Close()

	cli, err := relay.NewClient(relay.ClientConfig{
		ServerAddr: "127.0.0.1", ControlPort: ctrl, Token: "wrong-token-1",
		Tunnels: []config.Tunnel{{
			ID: "t1", Name: "x", Proto: "tcp", PortMode: "single", Port: 25565,
			PortStart: 25565, PortEnd: 25565, LocalHost: "127.0.0.1",
			RemoteStart: pub, RemoteEnd: pub, Enabled: true,
		}},
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	go cli.Run(ctx)
	defer cli.Stop()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		st := cli.Status()
		if st.Error != "" && st.Phase == "reconnecting" {
			if st.Error != "认证失败" {
				t.Fatalf("错误信息不明确：%s", st.Error)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("错误令牌未被拒绝")
}
