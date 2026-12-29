package relay_test

import (
	"context"
	"net"
	"testing"
	"time"

	"hqip/internal/config"
	"hqip/internal/relay"
)

// TestRelayClientStopResetsStatus Stop 之后客户端状态应复位为 stopped，
// 不能残留 connected / reconnecting。
func TestRelayClientStopResetsStatus(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cli, err := relay.NewClient(relay.ClientConfig{
		ServerAddr:  "127.0.0.1",
		ControlPort: dead,
		Token:       "test-token",
		Tunnels: []config.Tunnel{{
			ID: "t1", Name: "x", Proto: "tcp", PortMode: "single", Port: 25565,
			PortStart: 25565, PortEnd: 25565, LocalHost: "127.0.0.1",
			RemoteStart: 25565, RemoteEnd: 25565, Enabled: true,
		}},
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cli.Run(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for cli.Status().Phase == "idle" {
		if time.Now().After(deadline) {
			t.Fatal("客户端未开始运行")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cli.Stop()
	deadline = time.Now().Add(5 * time.Second)
	for {
		st := cli.Status()
		if st.Phase == "stopped" {
			if st.Running {
				t.Fatalf("停止后 Running 应为 false：%+v", st)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("停止后状态未复位：%+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
