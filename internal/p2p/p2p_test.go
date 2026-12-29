package p2p

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

// TestLocalDirect 在本机验证共享端/访问端完整链路：
// 连接码 → TCP 直连候选 → PSK 认证 → TLS 1.3 → 多路复用 → 本地端口转发。
func TestLocalDirect(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过耗时集成测试")
	}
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

	// 使用必然拒绝的 STUN 服务器，避免测试依赖外网；局域网候选仍然可用。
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
	code := share.Code()
	if code == "" {
		t.Fatal("empty code")
	}

	listenPort := freeLocalPort(t)
	access, err := ConnectAccess(ctx, AccessConfig{
		Code:       code,
		ListenHost: "127.0.0.1",
		ListenPort: listenPort,
		STUN:       bogusSTUN,
		Logger:     nil,
	})
	if err != nil {
		t.Fatalf("ConnectAccess: %v", err)
	}
	defer access.Close()

	deadline := time.Now().Add(20 * time.Second)
	for access.Status().Phase != PhaseConnected {
		if time.Now().After(deadline) {
			t.Fatalf("未连接：%+v", access.Status())
		}
		if access.Status().Phase == PhaseError {
			t.Fatalf("连接失败：%+v", access.Status())
		}
		time.Sleep(100 * time.Millisecond)
	}
	st := access.Status()
	if st.SAS == "" || len(st.SAS) != 6 {
		t.Fatalf("校验码异常：%+v", st)
	}
	t.Logf("路径=%s 校验码=%s 对端=%s", st.Path, st.SAS, st.PeerAddr)

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	payload := []byte("p2p-direct-echo")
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

	// 共享端应当显示相同校验码
	shSt := share.Status()
	if shSt.Phase != PhaseConnected {
		t.Fatalf("共享端状态异常：%+v", shSt)
	}
	if shSt.SAS != st.SAS {
		t.Fatalf("校验码不一致：共享端 %s 访问端 %s", shSt.SAS, st.SAS)
	}
}

func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}
