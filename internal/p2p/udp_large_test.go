package p2p

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"hqip/internal/proto"
)

// TestP2PUDPTransportLargeDatagram 强制走 UDP 打洞通道，验证超过 AEAD 单包上限
// （1300 字节）的业务 UDP 报文经分片发送与重组后能完整往返。
func TestP2PUDPTransportLargeDatagram(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
	// 本机 UDP 回显服务
	svcConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer svcConn.Close()
	svcPort := svcConn.LocalAddr().(*net.UDPAddr).Port
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := svcConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = svcConn.WriteToUDP(buf[:n], addr)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bogusSTUN := []string{"127.0.0.1:1"}
	share, err := StartShare(ctx, ShareConfig{
		LocalHost: "127.0.0.1",
		LocalPort: svcPort,
		Proto:     "udp",
		STUN:      bogusSTUN,
	})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	defer share.Stop()

	code, err := proto.DecodeCode(share.Code())
	if err != nil {
		t.Fatal(err)
	}
	var udpOnly []proto.Candidate
	for _, c := range code.Cand {
		if c.Net == "udp" {
			udpOnly = append(udpOnly, c)
		}
	}
	if len(udpOnly) == 0 {
		t.Fatal("没有 UDP 候选地址")
	}
	code.Cand = udpOnly
	encoded, err := code.Encode()
	if err != nil {
		t.Fatal(err)
	}

	listenPort := freeLocalPort(t)
	access, err := ConnectAccess(ctx, AccessConfig{
		Code:       encoded,
		ListenHost: "127.0.0.1",
		ListenPort: listenPort,
		STUN:       bogusSTUN,
	})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer access.Close()
	waitPhase(t, access, PhaseConnected, 30*time.Second)
	if st := access.Status(); st.Path != "UDP 打洞" {
		t.Fatalf("期望 UDP 打洞路径，实际 %s", st.Path)
	}

	ua, err := net.ResolveUDPAddr("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(listenPort)))
	if err != nil {
		t.Fatal(err)
	}
	uc, err := net.DialUDP("udp4", nil, ua)
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()

	for _, size := range []int{1200, 4000} {
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte('A' + i%26)
		}
		ok := false
		for attempt := 0; attempt < 6 && !ok; attempt++ {
			_ = uc.SetDeadline(time.Now().Add(1500 * time.Millisecond))
			if _, err := uc.Write(payload); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 70000)
			n, err := uc.Read(buf)
			if err != nil {
				continue
			}
			if bytes.Equal(buf[:n], payload) {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("P2P UDP %d 字节大包未能完整往返", size)
		}
	}
}
