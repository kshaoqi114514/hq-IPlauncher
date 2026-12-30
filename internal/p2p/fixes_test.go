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

// TestSameCodeConcurrentConnect 同码并发：同一共享端会话允许接入多台访问端（一对多），
// 两台同时使用同一个连接码都应进入 connected、校验码各自独立且数据都能通。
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

	waitPhase(t, a, PhaseConnected, 15*time.Second)
	waitPhase(t, b, PhaseConnected, 15*time.Second)
	sa, sb := a.Status(), b.Status()
	if sa.SAS == sb.SAS {
		t.Fatalf("两台设备的校验码不应相同：%s", sa.SAS)
	}

	// 共享端 peers 列表应包含两台设备，旧单设备字段取最新接入的那台。
	deadline := time.Now().Add(5 * time.Second)
	for {
		sh := share.Status()
		if sh.Phase == PhaseConnected && sh.PeerCount == 2 && len(sh.Peers) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("共享端未记录两台设备：%+v", sh)
		}
		time.Sleep(50 * time.Millisecond)
	}
	sh := share.Status()
	got := map[string]bool{}
	for _, p := range sh.Peers {
		if p.SAS == "" || p.Path == "" || p.PeerAddr == "" || p.Since == 0 {
			t.Fatalf("peers 条目字段缺失：%+v", p)
		}
		got[p.SAS] = true
	}
	if !got[sa.SAS] || !got[sb.SAS] {
		t.Fatalf("共享端校验码集合不匹配：%+v", sh.Peers)
	}
	if sh.SAS != sa.SAS && sh.SAS != sb.SAS {
		t.Fatalf("旧字段 sas 应取最新接入设备：%+v", sh)
	}
	echoViaPort(t, portA)
	echoViaPort(t, portB)

	// 断开一台：共享端仍有 1 台在线，另一台转发不受影响。
	b.Close()
	deadline = time.Now().Add(10 * time.Second)
	for {
		st := share.Status()
		if st.Phase == PhaseConnected && st.PeerCount == 1 && len(st.Peers) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("断开一台后状态异常：%+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	echoViaPort(t, portA)

	// 全部断开且码未过期：回到 waiting，连接码保留以便继续接入新设备。
	a.Close()
	deadline = time.Now().Add(10 * time.Second)
	for {
		st := share.Status()
		if st.Phase == PhaseWaiting && st.PeerCount == 0 && st.Code != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("全部断开后未回到 waiting：%+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestSecondDeviceSameCodeAndStoppedShareRejects 同码第二台设备可正常接入并转发；
// 共享端主动停止后状态应为 stopped 且清空连接码，新访问端应快速失败并提示“连接码已失效”。
func TestSecondDeviceSameCodeAndStoppedShareRejects(t *testing.T) {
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

	firstPort := freeLocalPort(t)
	first, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: firstPort, STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer first.Close()
	waitPhase(t, first, PhaseConnected, 15*time.Second)

	// 第二台设备使用同一个连接码：必须能接入（不再是“已用过的码”）。
	secondPort := freeLocalPort(t)
	second, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: secondPort, STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess(second): %v", err)
	}
	defer second.Close()
	waitPhase(t, second, PhaseConnected, 15*time.Second)
	echoViaPort(t, firstPort)
	echoViaPort(t, secondPort)

	// 共享端主动停止：状态必须收敛为 stopped 且清空连接码。
	share.Stop()
	waitPhase(t, first, PhaseStopped, 10*time.Second)
	st := share.Status()
	if st.Phase != PhaseStopped || st.Code != "" || st.PeerCount != 0 || len(st.Peers) != 0 {
		t.Fatalf("共享端停止后状态异常：%+v", st)
	}

	// 停止后新访问端使用旧连接码：应快速失败为“连接码已失效”。
	start := time.Now()
	third, err := ConnectAccess(ctx, AccessConfig{Code: code, ListenHost: "127.0.0.1", ListenPort: freeLocalPort(t), STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess(third): %v", err)
	}
	defer third.Close()
	deadline := time.Now().Add(14 * time.Second)
	for {
		st := third.Status()
		if st.Phase == PhaseAwaitReceipt {
			t.Fatalf("已停止的连接码不应进入等待回执：%+v", st)
		}
		if st.Phase == PhaseError {
			if !strings.Contains(st.Error, "连接码已失效") {
				t.Fatalf("提示不明确：%+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("已停止的共享端未快速失败：%+v", st)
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
