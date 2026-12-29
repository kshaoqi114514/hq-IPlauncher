package relay_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"hqip/internal/config"
	"hqip/internal/relay"
)

// TestRelayManyVisitorConnsNotThrottled 同一来源 IP 短时间连续建立 120 条访客 TCP 连接
// （每条都会触发客户端向服务端数据端口新建一条数据连接）。
// 旧实现把控制端口的 40/s（突发 80）按 IP 限额同样套在数据端口上，会误杀第 81 条之后的连接。
func TestRelayManyVisitorConnsNotThrottled(t *testing.T) {
	localPort, cleanup := startEcho(t)
	defer cleanup()

	ctrl := freePortTCP(t)
	data := freePortBoth(t)
	pub := freePortBoth(t)

	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost: "127.0.0.1", ControlPort: ctrl, DataPort: data, PublicIP: "127.0.0.1",
		Token: "burst-token-1", PortStart: pub, PortEnd: pub, IdentityDir: t.TempDir(),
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
		ServerAddr: "127.0.0.1", ControlPort: ctrl, Token: "burst-token-1",
		Tunnels: []config.Tunnel{{
			ID: "t1", Name: "突发", Proto: "tcp", PortMode: "single", Port: localPort,
			PortStart: localPort, PortEnd: localPort, LocalHost: "127.0.0.1",
			RemoteStart: pub, RemoteEnd: pub, Enabled: true,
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

	for round := 0; round < 3; round++ {
		var wg sync.WaitGroup
		errCh := make(chan error, 40)
		for i := 0; i < 40; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", pub), 3*time.Second)
				if err != nil {
					errCh <- err
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				if _, err := conn.Write([]byte("x")); err != nil {
					errCh <- err
					return
				}
				b := make([]byte, 1)
				if _, err := io.ReadFull(conn, b); err != nil {
					errCh <- err
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("第 %d 轮访客连接失败：%v", round+1, err)
		}
	}
}
