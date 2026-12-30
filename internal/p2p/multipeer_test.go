package p2p

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"hqip/internal/proto"
)

// TestReceiptPunchTwoDevices 一对多回执打洞：
// 两台访问端都因直连失败生成 HQ2 回执码，共享端在同一会话内连续接受两份回执，
// 两台设备最终都建立 UDP 回执隧道且共享端 peers 为 2。
func TestReceiptPunchTwoDevices(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	oldWindow := udpDirectWindow
	udpDirectWindow = 500 * time.Millisecond
	defer func() { udpDirectWindow = oldWindow }()

	svc := startEchoService(t)
	bogusSTUN := []string{"127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	share, err := StartShare(ctx, ShareConfig{LocalHost: "127.0.0.1", LocalPort: svc, Proto: "tcp", STUN: bogusSTUN})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	defer share.Stop()

	// 黑洞 UDP 套接字：把连接码的 UDP 候选全部改为不可达地址，迫使两台访问端走回执打洞。
	blackhole, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer blackhole.Close()
	code, err := proto.DecodeCode(share.Code())
	if err != nil {
		t.Fatal(err)
	}
	code.Cand = []proto.Candidate{{Net: "udp", Kind: "wan", Addr: blackhole.LocalAddr().String()}}
	encoded, err := code.Encode()
	if err != nil {
		t.Fatal(err)
	}
	stunAddr := startFakeSTUN(t)

	portA, portB := freeLocalPort(t), freeLocalPort(t)
	a, err := ConnectAccess(ctx, AccessConfig{Code: encoded, ListenHost: "127.0.0.1", ListenPort: portA, STUN: []string{stunAddr}})
	if err != nil {
		t.Fatalf("ConnectAccess A: %v", err)
	}
	defer a.Close()
	b, err := ConnectAccess(ctx, AccessConfig{Code: encoded, ListenHost: "127.0.0.1", ListenPort: portB, STUN: []string{stunAddr}})
	if err != nil {
		t.Fatalf("ConnectAccess B: %v", err)
	}
	defer b.Close()

	// 两台设备都应进入等待回执并给出各自的 HQ2 回执码。
	deadline := time.Now().Add(15 * time.Second)
	rA, rB := "", ""
	for {
		for _, pair := range []struct {
			a    *AccessSession
			code *string
		}{{a, &rA}, {b, &rB}} {
			st := pair.a.Status()
			if st.Phase == PhaseError {
				t.Fatalf("访问端提前失败：%+v", st)
			}
			if st.Phase == PhaseAwaitReceipt && *pair.code == "" {
				if !strings.HasPrefix(st.Receipt, proto.ReceiptPrefix) {
					t.Fatalf("回执码格式异常：%q", st.Receipt)
				}
				*pair.code = st.Receipt
			}
		}
		if rA != "" && rB != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("未等待到两份回执码：A=%+v B=%+v", a.Status(), b.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rA == rB {
		t.Fatal("两台设备的回执码不应相同")
	}

	// 共享端同一会话内连续接受两份回执；重复提交同一份必须被拒绝。
	if err := share.ApplyReceipt(rA); err != nil {
		t.Fatalf("ApplyReceipt A: %v", err)
	}
	if err := share.ApplyReceipt(rA); err == nil || !strings.Contains(err.Error(), "已提交过") {
		t.Fatalf("重复提交同一回执应被拒绝：%v", err)
	}
	if err := share.ApplyReceipt(rB); err != nil {
		t.Fatalf("ApplyReceipt B: %v", err)
	}

	// 两台设备均应进入已连接，路径为 UDP 回执打洞。
	waitPhase(t, a, PhaseConnected, 25*time.Second)
	waitPhase(t, b, PhaseConnected, 25*time.Second)
	sa, sb := a.Status(), b.Status()
	if sa.Path != "UDP 回执打洞" || sb.Path != "UDP 回执打洞" {
		t.Fatalf("期望 UDP 回执打洞，实际 A=%q B=%q", sa.Path, sb.Path)
	}
	if sa.SAS == sb.SAS {
		t.Fatalf("两台设备校验码不应相同：%s", sa.SAS)
	}

	deadline = time.Now().Add(5 * time.Second)
	for {
		sh := share.Status()
		if sh.PeerCount == 2 && len(sh.Peers) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("共享端未记录两台设备：%+v", sh)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// 两条独立隧道都能转发 TCP 业务。
	echoViaPort(t, portA)
	echoViaPort(t, portB)

	// 共享端已连接后仍可继续接受新回执：重复提交已连接设备的回执应被拒绝。
	if err := share.ApplyReceipt(rA); err == nil {
		t.Fatal("已连接设备重复提交回执应被拒绝")
	}
}

// TestAccessManualStopShowsStopped 访问端手动断开应显示“已停止”而非红色错误，
// 且共享端在线设备清零并回到 waiting（连接码未过期时仍可继续接入）。
func TestAccessManualStopShowsStopped(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	svc := startEchoService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	share, err := StartShare(ctx, ShareConfig{LocalHost: "127.0.0.1", LocalPort: svc, Proto: "tcp", STUN: []string{"127.0.0.1:1"}})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	defer share.Stop()

	access, err := ConnectAccess(ctx, AccessConfig{
		Code: share.Code(), ListenHost: "127.0.0.1", ListenPort: freeLocalPort(t), STUN: []string{"127.0.0.1:1"},
	})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	waitPhase(t, access, PhaseConnected, 15*time.Second)

	access.Close()
	st := access.Status()
	if st.Phase != PhaseStopped || st.Error != "" || !strings.Contains(st.Message, "已停止") {
		t.Fatalf("手动断开后应为已停止且无错误：%+v", st)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		sh := share.Status()
		if sh.Phase == PhaseWaiting && sh.PeerCount == 0 && sh.Code != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("访问端断开后共享端未回到 waiting：%+v", sh)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
