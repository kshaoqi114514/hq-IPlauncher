package relay

import (
	"hqip/internal/netx"
	"net"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeTunnelName(t *testing.T) {
	long := strings.Repeat("名", 60)
	cases := []struct {
		in   string
		want string
	}{
		{"", "未命名隧道"},
		{"  \n\t", "未命名隧道"},
		{"我的服务器\n第二行", "我的服务器第二行"},
		{"  正常名称  ", "正常名称"},
		{long, strings.Repeat("名", 48)},
	}
	for _, tc := range cases {
		if got := sanitizeTunnelName(tc.in); got != tc.want {
			t.Fatalf("sanitizeTunnelName(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
	}
}

// TestAddTunnelRejectsUnsafeIDAndSanitizesName 验证服务端不信任客户端上报的隧道参数：
// 非法 ID 在校验阶段直接拒绝，名称在返回与落库前完成清洗。
func TestAddTunnelRejectsUnsafeIDAndSanitizesName(t *testing.T) {
	s := &Server{}
	sess := &serverSession{tunnels: map[string]*tunnelBinding{}}
	for _, id := range []string{"", "bad id", "bad\nid", "../x", strings.Repeat("a", 33)} {
		res := s.addTunnel(sess, TunnelSpec{ID: id, Name: "n", Proto: "tcp", LocalHost: "127.0.0.1", LocalPort: 80})
		if res.Error == "" {
			t.Fatalf("非法隧道 ID %q 应被拒绝", id)
		}
	}
	res := s.addTunnel(sess, TunnelSpec{
		ID: "bad id", Name: "a\nb\x07" + strings.Repeat("x", 80),
		Proto: "tcp", LocalHost: "127.0.0.1", LocalPort: 80,
	})
	if strings.ContainsAny(res.Name, "\n\x07") || !utf8.ValidString(res.Name) || utf8.RuneCountInString(res.Name) > 48 {
		t.Fatalf("隧道名称未清洗：%q", res.Name)
	}
}

// TestAllowSessionUDPRateLimit 验证单会话 UDP 入站限速：超出令牌桶后丢弃并累计计数。
func TestAllowSessionUDPRateLimit(t *testing.T) {
	s := &Server{}
	sess := &serverSession{id: "s1", udpLimiter: netx.NewRateLimiter(1, 1)}
	if !s.allowSessionUDP(sess) {
		t.Fatal("突发额度内的首个数据报应放行")
	}
	if s.allowSessionUDP(sess) {
		t.Fatal("超过突发额度应被限速丢弃")
	}
	if got := sess.udpDrops.Load(); got != 1 {
		t.Fatalf("限速丢弃计数应为 1，实际 %d", got)
	}
	if !s.allowSessionUDP(&serverSession{id: "no-limiter"}) {
		t.Fatal("未配置限速器时应放行")
	}
}

// TestAddTunnelRollsBackReservedPortsOnListenFailure 验证 addTunnel 两阶段改造的回滚正确性：
// 端口区间预占后若某个端口被外部进程占用导致监听失败，已预占的端口必须全部释放。
func TestAddTunnelRollsBackReservedPortsOnListenFailure(t *testing.T) {
	s := &Server{
		cfg:       ServerConfig{ListenHost: "127.0.0.1", PortStart: 20000, PortEnd: 20500},
		clients:   map[string]*serverSession{},
		byTag:     map[uint32]*portBinding{},
		usedPorts: map[int]string{},
	}
	sess := &serverSession{id: "sess-1", tunnels: map[string]*tunnelBinding{}}
	s.clients[sess.id] = sess

	// 在 20000-20500 中找两个相邻空闲端口，并用外部监听占住第二个制造监听失败。
	p1, p2 := 0, 0
	for p := 20000; p < 20499; p++ {
		ln1, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			continue
		}
		_ = ln1.Close()
		ln2, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p+1)))
		if err != nil {
			continue
		}
		_ = ln2.Close()
		p1, p2 = p, p+1
		break
	}
	if p1 == 0 {
		t.Fatal("找不到两个连续空闲端口")
	}
	blocker, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p2)))
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()

	res := s.addTunnel(sess, TunnelSpec{
		ID: "rollback", Name: "rollback", Proto: "tcp",
		LocalHost: "127.0.0.1", LocalPort: 80, RemoteStart: p1, RemoteEnd: p2,
	})
	if res.Error == "" {
		t.Fatal("第二端口被占用时登记应失败")
	}
	s.mu.Lock()
	_, used1 := s.usedPorts[p1]
	_, used2 := s.usedPorts[p2]
	tagCount := len(s.byTag)
	s.mu.Unlock()
	if used1 || used2 || tagCount != 0 {
		t.Fatalf("失败后端口预占/标签未回滚：used1=%v used2=%v byTag=%d", used1, used2, tagCount)
	}
	// 第一端口应可被重新监听（说明之前创建的监听器已关闭）。
	probe, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p1)))
	if err != nil {
		t.Fatalf("回滚后端口 %d 仍被占用：%v", p1, err)
	}
	_ = probe.Close()
}
