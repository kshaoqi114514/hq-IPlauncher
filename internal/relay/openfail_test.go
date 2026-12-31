package relay_test

import (
	"context"
	"errors"
	"hqip/internal/config"
	"hqip/internal/relay"
	"net"
	"strconv"
	"testing"
	"time"
)

// TestRelayOpenFailClosesVisitorFast 验证客户端连不上本机服务时会立即回报服务端，
// 访客连接在秒级被断开，而不是白等 visitorTimeout（12 秒）。
func TestRelayOpenFailClosesVisitorFast(t *testing.T) {
	// 占一个端口后立刻释放：保证隧道指向的本机 TCP 服务不存在。
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := deadLn.Addr().(*net.TCPAddr).Port
	_ = deadLn.Close()

	// 控制端口、数据端口、外网端口都必须互不相同且避开 deadPort，
	// 否则服务端监听恰好"复活"死端口，客户端就能拨通而不是回报失败。
	used := map[int]bool{deadPort: true}
	pickTCP := func() int {
		for i := 0; i < 100; i++ {
			if p := freePortTCP(t); !used[p] {
				used[p] = true
				return p
			}
		}
		t.Fatal("无法分配不冲突的 TCP 端口")
		return 0
	}
	pickBoth := func() int {
		for i := 0; i < 100; i++ {
			if p := freePortBoth(t); !used[p] {
				used[p] = true
				return p
			}
		}
		t.Fatal("无法分配不冲突的 TCP/UDP 端口")
		return 0
	}
	ctrl, data, ext := pickTCP(), pickBoth(), pickTCP()

	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost:  "127.0.0.1",
		ControlPort: ctrl,
		DataPort:    data,
		PublicIP:    "127.0.0.1",
		Token:       "openfail-token",
		PortStart:   ext,
		PortEnd:     ext,
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx) }()
	select {
	case <-srv.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("中转服务端未就绪")
	}
	t.Cleanup(srv.Close)

	tunnel := config.Tunnel{
		ID: "openfail", Name: "死端口", Proto: "tcp", PortMode: "single",
		Port: deadPort, PortStart: deadPort, PortEnd: deadPort,
		LocalHost: "127.0.0.1", RemoteStart: ext, RemoteEnd: ext, Enabled: true,
	}
	cli, err := relay.NewClient(relay.ClientConfig{
		ServerAddr:  "127.0.0.1",
		ControlPort: ctrl,
		Token:       "openfail-token",
		Tunnels:     []config.Tunnel{tunnel},
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	go cli.Run(ctx)
	t.Cleanup(cli.Stop)
	deadline := time.Now().Add(8 * time.Second)
	for cli.Status().Phase != "connected" {
		if time.Now().After(deadline) {
			t.Fatalf("中转客户端未连接：%+v", cli.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}

	start := time.Now()
	vc, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(ext)), 3*time.Second)
	if err != nil {
		t.Fatalf("连接外网端口失败：%v", err)
	}
	defer vc.Close()
	_ = vc.SetReadDeadline(time.Now().Add(6 * time.Second))
	buf := make([]byte, 16)
	if _, rerr := vc.Read(buf); rerr == nil {
		t.Fatal("本机服务不可达时访客连接应被关闭")
	} else {
		var ne net.Error
		if errors.As(rerr, &ne) && ne.Timeout() {
			t.Fatal("访客连接未被提前断开，仍卡在等待客户端数据通道")
		}
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("open 失败回报过慢：%v（应远小于 visitorTimeout）", d)
	}
	// 回报失败不应打断控制连接：客户端仍保持 connected。
	if ph := cli.Status().Phase; ph != "connected" {
		t.Fatalf("回报 open 失败后客户端连接异常：%s", ph)
	}
}
