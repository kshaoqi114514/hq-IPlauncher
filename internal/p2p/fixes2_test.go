package p2p

import (
	"context"
	"encoding/binary"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"hqip/internal/proto"
)

// captureDatagram 记录 visitorUDP 发出的数据报，供测试断言每个访客都被转发。
type captureDatagram struct {
	mu   sync.Mutex
	sent [][]byte
}

func (c *captureDatagram) Send(p []byte) error {
	c.mu.Lock()
	c.sent = append(c.sent, append([]byte(nil), p...))
	c.mu.Unlock()
	return nil
}

func (c *captureDatagram) Recv(timeout time.Duration) ([]byte, error) {
	time.Sleep(timeout)
	return nil, errDgramTimeout
}

func (c *captureDatagram) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sent)
}

func (c *captureDatagram) ids() []uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]uint32, 0, len(c.sent))
	for _, p := range c.sent {
		if len(p) >= 4 {
			out = append(out, binary.BigEndian.Uint32(p[:4]))
		}
	}
	return out
}

// TestVisitorUDPBeyond256Sources 访问端 UDP 访客映射表累计超过 256 个不同源端口后，
// 新访客的数据报仍必须被转发（按最久未活跃淘汰旧映射），不能静默丢弃。
func TestVisitorUDPBeyond256Sources(t *testing.T) {
	ln, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	dg := &captureDatagram{}
	v := newVisitorUDP(ln, dg)
	t.Cleanup(func() { _ = ln.Close() })

	const total = 300
	socks := make([]*net.UDPConn, 0, total)
	for i := 0; i < total; i++ {
		s, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatal(err)
		}
		socks = append(socks, s)
	}
	t.Cleanup(func() {
		for _, s := range socks {
			_ = s.Close()
		}
	})

	// 260 个源端口之后（超过旧实现的 256 上限）仍要求逐个被转发。
	// 先快速发满 300 个，再检查转发数量与映射表规模。
	addr := ln.LocalAddr().(*net.UDPAddr)
	for _, s := range socks {
		if _, err := s.WriteToUDP([]byte("udp-ping"), addr); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(8 * time.Second)
	for dg.count() < total {
		if time.Now().After(deadline) {
			t.Fatalf("访客数据报未被全部转发：已转发 %d / %d（超过 %d 个源端口后被丢弃）", dg.count(), total, maxVisitorUDP)
		}
		time.Sleep(10 * time.Millisecond)
	}

	v.mu.Lock()
	bySrc, byID, last := len(v.bySrc), len(v.byID), len(v.last)
	v.mu.Unlock()
	if bySrc > maxVisitorUDP || byID > maxVisitorUDP || last > maxVisitorUDP {
		t.Fatalf("访客映射表超过上限：bySrc=%d byID=%d last=%d", bySrc, byID, last)
	}

	// 每个访客都应分到互不相同的会话 ID。
	seen := make(map[uint32]bool)
	for _, id := range dg.ids() {
		if seen[id] {
			t.Fatalf("会话 ID 重复：%d", id)
		}
		seen[id] = true
	}
	if len(seen) != total {
		t.Fatalf("会话 ID 数量不符：%d != %d", len(seen), total)
	}
}

// chanDatagram 用通道实现的 datagramIO，供 serveTunnelUDP 测试使用。
type chanDatagram struct {
	in  chan []byte
	out chan []byte
}

func (c *chanDatagram) Send(p []byte) error {
	select {
	case c.out <- append([]byte(nil), p...):
	default:
	}
	return nil
}

func (c *chanDatagram) Recv(timeout time.Duration) ([]byte, error) {
	select {
	case p := <-c.in:
		return p, nil
	case <-time.After(timeout):
		return nil, errDgramTimeout
	}
}

// TestServeTunnelUDPBeyond256Peers 共享端 serveTunnelUDP 的 peers 表超过 256 个访客后，
// 仍要继续为新访客转发并收到回包（淘汰最久未活跃的 peer），不能丢弃新访客。
func TestServeTunnelUDPBeyond256Peers(t *testing.T) {
	echo, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echo.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := echo.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = echo.WriteToUDP(buf[:n], from)
		}
	}()

	dg := &chanDatagram{in: make(chan []byte, 8), out: make(chan []byte, 64)}
	go serveTunnelUDP(dg, echo.LocalAddr().String(), true)

	const total = 270
	for id := uint32(1); id <= total; id++ {
		pkt := make([]byte, 4+4)
		binary.BigEndian.PutUint32(pkt[:4], id)
		copy(pkt[4:], []byte("echo"))
		dg.in <- pkt
		select {
		case got := <-dg.out:
			if len(got) < 4 || binary.BigEndian.Uint32(got[:4]) != id {
				t.Fatalf("第 %d 个访客收到的转发应答不匹配", id)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("第 %d 个访客的数据报未被转发（超过 %d 个 peer 后被丢弃）", id, maxVisitorUDP)
		}
	}
}

// TestTamperedFingerprintFailsFast 篡改连接码里的证书指纹后，访问端应快速失败并给出
// “证书指纹不一致”的明确提示，而不是继续打洞 / 进入等待回执空等。
func TestTamperedFingerprintFailsFast(t *testing.T) {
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

	code, err := proto.DecodeCode(share.Code())
	if err != nil {
		t.Fatalf("DecodeCode: %v", err)
	}
	fp := []byte(code.FP)
	if fp[0] == '0' {
		fp[0] = '1'
	} else {
		fp[0] = '0'
	}
	code.FP = string(fp)
	tampered, err := code.Encode()
	if err != nil {
		t.Fatalf("Encode(tampered): %v", err)
	}

	start := time.Now()
	access, err := ConnectAccess(ctx, AccessConfig{Code: tampered, ListenHost: "127.0.0.1", ListenPort: freeLocalPort(t), STUN: bogus})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer access.Close()

	deadline := time.Now().Add(14 * time.Second)
	for {
		st := access.Status()
		if st.Phase == PhaseAwaitReceipt {
			t.Fatalf("篡改指纹的码不应进入等待回执：%+v", st)
		}
		if st.Phase == PhaseError {
			if !strings.Contains(st.Error, "指纹") {
				t.Fatalf("提示不明确：%+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("篡改指纹的码未快速失败：%+v", st)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("失败耗时过长：%v", d)
	}
	if sh := share.Status(); sh.Phase != PhaseWaiting {
		t.Fatalf("共享端不应被占用：%+v", sh)
	}
}
