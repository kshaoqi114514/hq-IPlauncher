package p2p

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// startEchoService 启动一个本机 TCP 回显服务，返回其端口。
func startEchoService(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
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
	return ln.Addr().(*net.TCPAddr).Port
}

// waitPhase 轮询等待访问端进入指定阶段。
func waitPhase(t *testing.T, a *AccessSession, want Phase, timeout time.Duration) Status {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st := a.Status()
		if st.Phase == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待阶段 %s 超时，当前：%+v", want, st)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func echoViaPort(t *testing.T, port int) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("连接本地映射端口失败：%v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	payload := []byte("fix-echo")
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("读取回显失败：%v", err)
	}
	if string(buf) != string(payload) {
		t.Fatalf("回显不一致：%q", buf)
	}
}

// TestSameCodeConcurrentConnect 同码并发：两台访问端同时使用同一个连接码，
// 只能有一台保持“已连接”（校验码与共享端一致、数据可通），落败方必须退出已连接状态，
// 不能出现双方都显示已连接的假连接。
func TestSameCodeConcurrentConnect(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	svc := startEchoService(t)
	bogus := []string{"127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	share, err := StartShare(ctx, ShareConfig{LocalHost: "127.0.0.1", LocalPort: svc, Proto: "tcp", STUN: bogus})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	defer share.Stop()
	code := share.Code()

	portA, portB := freeLocalPort(t), freeLocalPort(t)
	a, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: portA, STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess A: %v", err)
	}
	defer a.Close()
	b, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: portB, STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess B: %v", err)
	}
	defer b.Close()

	// 等到至少一台进入 connected
	deadline := time.Now().Add(15 * time.Second)
	for a.Status().Phase != PhaseConnected && b.Status().Phase != PhaseConnected {
		if time.Now().After(deadline) {
			t.Fatalf("并发连接未成功：A=%+v B=%+v", a.Status(), b.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}
	// 留出时间让落败方收敛
	time.Sleep(1500 * time.Millisecond)

	winner, winnerPort, loser := (*AccessSession)(nil), 0, (*AccessSession)(nil)
	connA, connB := a.Status().Phase == PhaseConnected, b.Status().Phase == PhaseConnected
	switch {
	case connA && !connB:
		winner, winnerPort, loser = a, portA, b
	case connB && !connA:
		winner, winnerPort, loser = b, portB, a
	default:
		t.Fatalf("期望恰好一台保持已连接（A=%+v B=%+v）", a.Status(), b.Status())
	}
	if lp := loser.Status().Phase; lp != PhaseStopped && lp != PhaseError {
		t.Fatalf("落败方不应停留在 %s：%+v", lp, loser.Status())
	}
	// 胜出方与共享端校验码一致，且数据确实能通
	shSt := share.Status()
	wSt := winner.Status()
	if shSt.Phase != PhaseConnected || shSt.SAS != wSt.SAS {
		t.Fatalf("校验码不一致：共享端 %+v，胜出方 %+v", shSt, wSt)
	}
	echoViaPort(t, winnerPort)
	t.Logf("胜出方路径=%s 校验码=%s（落败方已转为 %s）", wSt.Path, wSt.SAS, loser.Status().Phase)
}

// TestAccessReleasesPortAfterPeerStop 对端停止后，访问端本机监听端口必须释放，
// 同一端口可以立即重新连接。
func TestAccessReleasesPortAfterPeerStop(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	svc := startEchoService(t)
	bogus := []string{"127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	share, err := StartShare(ctx, ShareConfig{LocalHost: "127.0.0.1", LocalPort: svc, Proto: "tcp", STUN: bogus})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	code := share.Code()
	port := freeLocalPort(t)
	access, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: port, STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer access.Close()
	waitPhase(t, access, PhaseConnected, 15*time.Second)

	// 对端断开（停止共享端）
	share.Stop()
	waitPhase(t, access, PhaseStopped, 10*time.Second)

	// 同一端口应已释放，可再次监听
	again, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: port, STUN: bogus})
	if err != nil {
		t.Fatalf("端口未释放，重新连接失败：%v", err)
	}
	again.Close()
}

// TestUsedCodeFailsWithCodeUsed 已用过的连接码再次连接：应快速失败并给出“连接码已失效”的明确提示，
// 而不是继续打洞/进入等待回执阶段。
func TestUsedCodeFailsWithCodeUsed(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	svc := startEchoService(t)
	bogus := []string{"127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	share, err := StartShare(ctx, ShareConfig{LocalHost: "127.0.0.1", LocalPort: svc, Proto: "tcp", STUN: bogus})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	defer share.Stop()
	code := share.Code()

	firstPort := freeLocalPort(t)
	first, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: firstPort, STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer first.Close()
	waitPhase(t, first, PhaseConnected, 15*time.Second)
	if share.Status().Phase != PhaseConnected {
		t.Fatalf("共享端未进入已连接：%+v", share.Status())
	}

	// 第二台设备使用同一个已使用的连接码
	start := time.Now()
	second, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: freeLocalPort(t), STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess(second): %v", err)
	}
	defer second.Close()
	deadline := time.Now().Add(14 * time.Second)
	for {
		st := second.Status()
		if st.Phase == PhaseAwaitReceipt {
			t.Fatalf("已使用的连接码不应进入等待回执：%+v", st)
		}
		if st.Phase == PhaseError {
			if !strings.Contains(st.Error, "连接码已失效") {
				t.Fatalf("提示不明确：%+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("已使用的连接码未快速失败：%+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("失败耗时过长：%v", d)
	}
}

// TestIsConnRefused 本机对已关闭端口拨号应被识别为“连接被拒绝”。
func TestIsConnRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatal("预期连接被拒绝")
	}
	if !isConnRefused(err) {
		t.Fatalf("拒绝错误未被识别：%v", err)
	}
}
