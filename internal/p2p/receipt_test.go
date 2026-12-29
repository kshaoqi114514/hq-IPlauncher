package p2p

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"hqip/internal/proto"
)

// startFakeSTUN 启动一个本地最小 STUN 响应器：把观测到的来源地址作为
// XOR-MAPPED-ADDRESS 返回给查询者（不处理 CHANGE-REQUEST，探测结果会按 NAT3 推断）。
func startFakeSTUN(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			// 只需要合法绑定请求：头 20 字节，magic cookie 0x2112A442。
			if n < 20 || binary.BigEndian.Uint32(buf[4:8]) != 0x2112A442 {
				continue
			}
			ip4 := from.IP.To4()
			if ip4 == nil {
				continue
			}
			resp := make([]byte, 20+12)
			binary.BigEndian.PutUint16(resp[0:], 0x0101) // Binding Success
			binary.BigEndian.PutUint16(resp[2:], 12)
			copy(resp[4:20], buf[4:20]) // cookie + txid
			binary.BigEndian.PutUint16(resp[20:], 0x0020)
			binary.BigEndian.PutUint16(resp[22:], 8)
			resp[25] = 0x01
			binary.BigEndian.PutUint16(resp[26:], uint16(from.Port)^0x2112)
			for i := 0; i < 4; i++ {
				resp[28+i] = ip4[i] ^ resp[4+i]
			}
			_, _ = pc.WriteToUDP(resp, from)
		}
	}()
	return pc.LocalAddr().String()
}

// TestReceiptPunch 验证双方都在“端口受限 NAT”后（共享端收不到访问端首包）时，
// 访问端超时后进入等待回执阶段并生成 HQ2- 回执码；共享端接受回执码后主动打洞，
// 双方随即建立 RUDP + TLS 隧道并转发本地 TCP 业务。
//
// 模拟方式：连接码里的 UDP 候选指向一个只收不回的“黑洞”套接字，使访问端直接
// 打洞必然超时；回执码里的映射地址由本地假 STUN 给出（即访问端打洞套接字真实地址）。
func TestReceiptPunch(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	oldWindow := udpDirectWindow
	udpDirectWindow = 500 * time.Millisecond
	defer func() { udpDirectWindow = oldWindow }()

	// 回显服务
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

	// 黑洞 UDP 套接字：只接收、不应答，模拟“共享端 NAT 把访问端首包丢掉”。
	blackhole, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer blackhole.Close()

	// 改写连接码：只保留一个不可达的 UDP 候选，迫使访问端直接打洞超时。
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
	listenPort := freeLocalPort(t)
	access, err := ConnectAccess(ctx, AccessConfig{
		Code:       encoded,
		ListenHost: "127.0.0.1",
		ListenPort: listenPort,
		STUN:       []string{stunAddr},
	})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer access.Close()

	// 1. 直接打洞超时后进入等待回执阶段，并给出 HQ2- 回执码。
	deadline := time.Now().Add(15 * time.Second)
	var receipt string
	for {
		st := access.Status()
		if st.Phase == PhaseAwaitReceipt {
			receipt = st.Receipt
			break
		}
		if st.Phase == PhaseError {
			t.Fatalf("访问端提前失败：%+v", st)
		}
		if time.Now().After(deadline) {
			t.Fatalf("未进入等待回执阶段：%+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.HasPrefix(receipt, proto.ReceiptPrefix) {
		t.Fatalf("回执码格式异常：%q", receipt)
	}

	// 2. 回执码校验：错码/损坏的码必须被拒绝。
	if err := share.ApplyReceipt("HQ2-invalid"); err == nil {
		t.Fatal("非法回执码应被拒绝")
	}
	mid := len(receipt) / 2
	flip := byte('A')
	if receipt[mid] == 'A' {
		flip = 'B'
	}
	broken := receipt[:mid] + string(flip) + receipt[mid+1:]
	if err := share.ApplyReceipt(broken); err == nil {
		t.Fatal("损坏的回执码应被拒绝")
	}

	// 3. 共享端接受回执码，开始反向打洞。
	if err := share.ApplyReceipt(receipt); err != nil {
		t.Fatalf("ApplyReceipt: %v", err)
	}
	if err := share.ApplyReceipt(receipt); err == nil {
		t.Fatal("重复提交回执码应被拒绝")
	}

	// 4. 等待隧道建立。
	deadline = time.Now().Add(20 * time.Second)
	for access.Status().Phase != PhaseConnected {
		st := access.Status()
		if st.Phase == PhaseError {
			t.Fatalf("回执打洞失败：%+v", st)
		}
		if time.Now().After(deadline) {
			t.Fatalf("回执打洞超时未连接：%+v", st)
		}
		time.Sleep(100 * time.Millisecond)
	}
	st := access.Status()
	if st.Path != "UDP 回执打洞" {
		t.Fatalf("期望路径 UDP 回执打洞，实际 %q", st.Path)
	}
	if st.Receipt != "" {
		t.Fatalf("连接后应收起回执码：%+v", st)
	}
	if len(st.SAS) != 6 {
		t.Fatalf("校验码异常：%+v", st)
	}
	shSt := share.Status()
	if shSt.Phase != PhaseConnected || shSt.SAS != st.SAS {
		t.Fatalf("共享端状态异常：%+v（访问端校验码 %s）", shSt, st.SAS)
	}
	t.Logf("回执打洞成功：路径=%s 校验码=%s 对端=%s", st.Path, st.SAS, st.PeerAddr)

	// 5. 验证经隧道转发本地 TCP 业务。
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	payload := []byte("receipt-punch-echo")
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("回显读取失败：%v", err)
	}
	if string(buf) != string(payload) {
		t.Fatalf("回显内容不一致：%q", buf)
	}
}
