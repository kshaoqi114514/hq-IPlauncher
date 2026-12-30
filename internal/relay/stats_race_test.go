package relay

import (
	"crypto/tls"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"hqip/internal/tlsutil"
)

// freeLocalPort 申请一个当前空闲的本机 TCP 端口用于隧道绑定测试。
func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("申请空闲端口失败：%v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// newStatsTestServer 构造一个不启动监听的最小服务端与一个已握手的测试会话。
// 测试只覆盖内存状态机与统计推送路径，不依赖真实网络客户端。
func newStatsTestServer(t *testing.T) (*Server, *serverSession) {
	t.Helper()
	srv, err := NewServer(ServerConfig{
		ListenHost:  "127.0.0.1",
		ControlPort: 17000,
		DataPort:    17002,
		PublicIP:    "127.0.0.1",
		PortStart:   20000,
		PortEnd:     21000,
		IdentityDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvID, err := tlsutil.NewIdentity("stats-test-server")
	if err != nil {
		t.Fatalf("生成服务端测试身份失败：%v", err)
	}
	cliID, err := tlsutil.NewIdentity("stats-test-client")
	if err != nil {
		t.Fatalf("生成客户端测试身份失败：%v", err)
	}
	sp, cp := net.Pipe()
	srvTLS := tls.Server(sp, tlsutil.ServerConfig(srvID, cliID.Fingerprint, nil))
	cliTLS := tls.Client(cp, tlsutil.ClientConfig(cliID, srvID.Fingerprint, nil))
	go func() { _ = cliTLS.Handshake() }()
	if err := srvTLS.Handshake(); err != nil {
		t.Fatalf("测试 TLS 握手失败：%v", err)
	}
	// 对端持续读取，避免服务端 send 因管道无缓冲而阻塞。
	go func() { _, _ = io.Copy(io.Discard, cliTLS) }()

	sess := &serverSession{
		id:        "stats-test-client",
		name:      "stats-test",
		conn:      srvTLS,
		created:   time.Now(),
		sessionID: 1,
		tunnels:   make(map[string]*tunnelBinding),
		closed:    make(chan struct{}),
		udpQ:      make(chan []byte, 1),
	}
	srv.clients[sess.id] = sess
	srv.bySession[sess.sessionID] = sess
	return srv, sess
}

// TestPushStatsConcurrentWithRegister 回归固定 P0 并发缺陷：
// 旧实现 pushStats 在释放 s.mu 后遍历 sess.tunnels，而 handleRegister →
// addTunnel / dropTunnels 在持锁下增删同一 map；两者并发时 Go 运行时会以
// "concurrent map iteration and map write" 直接终止整个服务端进程（不可 recover）。
// 在 CI 的 `go test -race` 下，旧实现会因未同步的 map 读/写被稳定判为数据竞争。
func TestPushStatsConcurrentWithRegister(t *testing.T) {
	srv, sess := newStatsTestServer(t)
	defer srv.Close()

	port := freeLocalPort(t)
	spec := TunnelSpec{
		ID:          "stats-race",
		Name:        "stats-race",
		Proto:       "tcp",
		LocalHost:   "127.0.0.1",
		LocalPort:   1,
		RemoteStart: port,
		RemoteEnd:   port,
	}

	const (
		readers     = 4
		iterations  = 2000
		registerCnt = 1000
	)
	var wg sync.WaitGroup
	wg.Add(readers + 1)
	for r := 0; r < readers; r++ {
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				srv.pushStats()
			}
		}()
	}
	go func() {
		defer wg.Done()
		for i := 0; i < registerCnt; i++ {
			srv.handleRegister(sess, &message{Type: msgRegister, Tunnels: []TunnelSpec{spec}})
		}
	}()
	wg.Wait()
}
