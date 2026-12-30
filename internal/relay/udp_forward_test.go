package relay_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"hqip/internal/config"
	"hqip/internal/relay"
)

// findAdjacentUDPPorts 找到一对相邻的空闲 UDP 端口（p, p+1），并占用它们返回清理函数。
// 留空返回的 socket 需由调用方关闭后再给回显服务绑定，这里采用“先探测后释放”的方式。
func findAdjacentUDPPorts(t *testing.T) (int, int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		a, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			continue
		}
		p := a.LocalAddr().(*net.UDPAddr).Port
		b, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p + 1})
		_ = a.Close()
		if err != nil {
			continue
		}
		_ = b.Close()
		return p, p + 1
	}
	t.Fatal("无法找到相邻空闲 UDP 端口")
	return 0, 0
}

// startUDPEcho 启动 UDP 回显服务，返回带前缀的结果。
func startUDPEcho(t *testing.T, port int, prefix string) func() {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("绑定 UDP 回显端口 %d 失败：%v", port, err)
	}
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			out := append([]byte(prefix), buf[:n]...)
			_, _ = pc.WriteToUDP(out, addr)
		}
	}()
	return func() { _ = pc.Close() }
}

// startRelayFixture 启动一个中转服务端与一个已连接的客户端，返回服务端/客户端与清理函数。
func startRelayFixture(t *testing.T, tunnel config.Tunnel, portStart, portEnd int) (*relay.Server, *relay.Client) {
	t.Helper()
	if portStart == 0 {
		portStart = tunnel.RemoteStart
		portEnd = tunnel.RemoteEnd
	}
	// 控制/数据端口不能落在隧道公网端口区间内（否则服务端监听冲突导致登记失败）。
	var ctrl, data int
	for i := 0; i < 50; i++ {
		ctrl = freePortTCP(t)
		data = freePortBoth(t)
		if (ctrl < portStart || ctrl > portEnd) && (data < portStart || data > portEnd) && ctrl != data {
			break
		}
		ctrl, data = 0, 0
	}
	if ctrl == 0 || data == 0 {
		t.Fatal("无法分配不与隧道端口冲突的控制/数据端口")
	}
	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost:  "127.0.0.1",
		ControlPort: ctrl,
		DataPort:    data,
		PublicIP:    "127.0.0.1",
		Token:       "udp-test-token",
		PortStart:   portStart,
		PortEnd:     portEnd,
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
		t.Fatal("服务端未就绪")
	}
	t.Cleanup(srv.Close)

	cli, err := relay.NewClient(relay.ClientConfig{
		ServerAddr:  "127.0.0.1",
		ControlPort: ctrl,
		Token:       "udp-test-token",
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
			t.Fatalf("客户端未连接：%+v", cli.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}
	return srv, cli
}

func sendUDPExpect(t *testing.T, port int, payload []byte, wantPrefix string) {
	t.Helper()
	ua, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	uc, err := net.DialUDP("udp4", nil, ua)
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	for i := 0; i < 8; i++ {
		_ = uc.SetDeadline(time.Now().Add(800 * time.Millisecond))
		if _, err := uc.Write(payload); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 70000)
		n, err := uc.Read(buf)
		if err != nil {
			continue
		}
		got := buf[:n]
		if wantPrefix != "" {
			if !strings.HasPrefix(string(got), wantPrefix) {
				head := got
				if len(head) > len(wantPrefix) {
					head = head[:len(wantPrefix)]
				}
				t.Fatalf("端口 %d 回包前缀不符：期望 %q，实际前缀 %q", port, wantPrefix, string(head))
			}
			got = got[len(wantPrefix):]
		}
		if string(got) != string(payload) {
			t.Fatalf("端口 %d UDP 回显不一致：发送 %d 字节，收到 %d 字节", port, len(payload), len(got))
		}
		return
	}
	t.Fatalf("端口 %d UDP 未收到回显（payload=%d 字节）", port, len(payload))
}

// TestRelayUDPLargeDatagram 验证超过 AEAD 单包上限（1300 字节）的 UDP 业务报文
// 能经中转 UDP 通道分片发送并完整重组回显，而不是被静默丢弃。
func TestRelayUDPLargeDatagram(t *testing.T) {
	localPort, cleanup := startEcho(t)
	defer cleanup()
	pub := freePortBoth(t)

	tunnel := config.Tunnel{
		ID: "large-udp", Name: "大包 UDP", Proto: "udp", PortMode: "single",
		Port: localPort, PortStart: localPort, PortEnd: localPort,
		LocalHost: "127.0.0.1", RemoteStart: pub, RemoteEnd: pub, Enabled: true,
	}
	startRelayFixture(t, tunnel, 0, 0)

	for _, size := range []int{1200, 2500, 8000} {
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte('a' + i%26)
		}
		if size == 2500 {
			// 校验内容可区分
			payload[0] = 'S'
			payload[size-1] = 'E'
		}
		sendUDPExpect(t, pub, payload, "")
	}
}

// TestRelayUDPRangeOffset 验证端口范围 UDP 隧道按端口偏移转发：
// 外网端口 remoteStart+n 必须落到本机 localPort+n，而不是全部落到起始端口。
func TestRelayUDPRangeOffset(t *testing.T) {
	localStart, localEnd := findAdjacentUDPPorts(t)
	// 先占住本机回显端口，再去找外网端口对，避免两次探测拿到同一组端口。
	stop0 := startUDPEcho(t, localStart, "p0:")
	defer stop0()
	stop1 := startUDPEcho(t, localEnd, "p1:")
	defer stop1()
	pubStart, pubEnd := findAdjacentUDPPorts(t)

	tunnel := config.Tunnel{
		ID: "range-udp", Name: "范围 UDP", Proto: "udp", PortMode: "range",
		Port: localStart, PortStart: localStart, PortEnd: localEnd,
		LocalHost: "127.0.0.1", RemoteStart: pubStart, RemoteEnd: pubEnd, Enabled: true,
	}
	srv, cli := startRelayFixture(t, tunnel, pubStart, pubEnd)

	// 登记结果应包含两个外网端口与各自标签
	st := cli.Status()
	if len(st.Tunnels) != 1 || st.Tunnels[0].Error != "" {
		raw, _ := json.Marshal(st)
		t.Fatalf("隧道登记失败：%s", raw)
	}
	srvSt := srv.Status()
	if len(srvSt.Clients) != 1 || len(srvSt.Clients[0].Tunnels) != 1 ||
		srvSt.Clients[0].Tunnels[0].RemoteStart != pubStart ||
		srvSt.Clients[0].Tunnels[0].RemoteEnd != pubEnd {
		raw, _ := json.Marshal(srvSt)
		t.Fatalf("服务端端口分配异常：%s", raw)
	}

	sendUDPExpect(t, pubStart, []byte("first-port"), "p0:")
	sendUDPExpect(t, pubEnd, []byte("second-port"), "p1:")
}
