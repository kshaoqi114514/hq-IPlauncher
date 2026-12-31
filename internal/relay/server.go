package relay

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hqip/internal/aeadchan"
	"hqip/internal/config"
	"hqip/internal/frag"
	"hqip/internal/logx"
	"hqip/internal/netx"
	"hqip/internal/proto"
	"hqip/internal/stun"
	"hqip/internal/tlsutil"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// udpDropLogEvery 是 UDP 丢弃日志的采样间隔，避免限速/队列满时刷屏。
const udpDropLogEvery = 1000

// ServerConfig 是中转服务端配置。
type ServerConfig struct {
	ListenHost  string
	ControlPort int
	DataPort    int
	PublicIP    string
	Token       string
	// TokenHash / TokenSalt 允许只保存令牌哈希（服务端不落盘明文）。
	TokenHash   []byte
	TokenSalt   []byte
	PortStart   int
	PortEnd     int
	STUN        []string
	IdentityDir string
	Logger      *logx.Logger
	// Limits 是可选运行限制；零值字段使用默认值（见 ServerLimits.WithDefaults）。
	Limits ServerLimits
}

// ClientInfo 是服务端视角的在线客户端。
type ClientInfo struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	RemoteAddr  string       `json:"remoteAddr"`
	ConnectedAt string       `json:"connectedAt"`
	Duration    int64        `json:"duration"`
	Tunnels     []TunnelStat `json:"tunnels"`
}

// ServerStatus 是中转服务端状态。
type ServerStatus struct {
	Running     bool           `json:"running"`
	PublicIP    string         `json:"publicIP"`
	ControlPort int            `json:"controlPort"`
	DataPort    int            `json:"dataPort"`
	Token       string         `json:"token"`
	PortStart   int            `json:"portStart"`
	PortEnd     int            `json:"portEnd"`
	Clients     []ClientInfo   `json:"clients"`
	Error       string         `json:"error"`
	History     []HistoryPoint `json:"history,omitempty"`
}

type serverSession struct {
	id        string
	name      string
	fp        [32]byte
	remote    string
	conn      *tls.Conn
	wmu       sync.Mutex
	created   time.Time
	sessionID uint64

	tunnels map[string]*tunnelBinding

	udp        *aeadchan.Channel
	udpFrag    *frag.Chan
	udpAddr    atomic.Pointer[net.UDPAddr]
	udpQ       chan []byte
	udpLimiter *netx.RateLimiter
	udpDrops   atomic.Uint64 // 超过单会话限速丢弃的数据报累计数
	udpQFull   atomic.Uint64 // 入站队列满丢弃的数据报累计数

	closed    chan struct{}
	closeOnce sync.Once
	bytesIn   atomic.Uint64
	bytesOut  atomic.Uint64
}

func (s *serverSession) send(m *message) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return proto.WriteJSON(s.conn, m)
}

func (s *serverSession) close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		_ = s.conn.Close()
	})
}

type portBinding struct {
	port   int
	tag    uint32
	tunnel *tunnelBinding

	tcpLn   net.Listener
	udpConn *net.UDPConn

	// visitors 维护本外网端口上的「访客来源地址 ↔ 会话 ID」映射与 LRU 淘汰。
	visitors *netx.VisitorTable
}

type tunnelBinding struct {
	id    string
	name  string
	spec  TunnelSpec
	sess  *serverSession
	ports []*portBinding

	conns    atomic.Int64
	bytesIn  atomic.Uint64
	bytesOut atomic.Uint64
}

type pendingVisitor struct {
	conn   net.Conn
	tunnel *tunnelBinding
	port   int
	ch     chan net.Conn
	// fail 在客户端回报无法转发（本地服务拨号失败等）时关闭，提前结束访客等待。
	fail chan struct{}
	at   time.Time
}

// Server 是中转服务端。
type Server struct {
	cfg       ServerConfig
	id        *tlsutil.Identity
	salt      []byte
	tokenHash []byte
	publicIP  string
	token     string

	mu        sync.Mutex
	clients   map[string]*serverSession
	bySession map[uint64]*serverSession
	byTag     map[uint32]*portBinding
	usedPorts map[int]string
	pending   map[string]*pendingVisitor
	closed    bool

	ln      net.Listener
	dln     net.Listener
	udpSock *net.UDPConn

	stop       chan struct{}
	stopOnce   sync.Once
	sem        chan struct{}
	visitorSem chan struct{}
	ready      chan struct{}
	readyOnce  sync.Once

	limitMu    sync.Mutex
	limits     map[string]*netx.RateLimiter
	dataLimits map[string]*netx.RateLimiter

	// lim 是已补全默认值并校验过的运行限制。
	lim ServerLimits
	// history 保存最近采样点（受 s.mu 保护），Status 返回其副本。
	history []HistoryPoint

	status   ServerStatus
	statusMu sync.Mutex
}

// NewServer 创建服务端。令牌为空时自动生成强随机令牌。
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.ControlPort < 100 || cfg.ControlPort > 65535 {
		return nil, errors.New("控制端口必须在 100-65535 之间")
	}
	if cfg.DataPort < 100 || cfg.DataPort > 65535 {
		return nil, errors.New("数据端口必须在 100-65535 之间")
	}
	if cfg.DataPort == cfg.ControlPort {
		return nil, errors.New("数据端口不能与控制端口相同")
	}
	if cfg.PortStart < 100 || cfg.PortEnd > 65535 || cfg.PortStart > cfg.PortEnd {
		return nil, errors.New("隧道端口范围必须在 100-65535 之间")
	}
	if cfg.ListenHost == "" {
		cfg.ListenHost = "0.0.0.0"
	}
	cfg.Limits = cfg.Limits.WithDefaults()
	if cfg.IdentityDir == "" {
		return nil, errors.New("缺少服务端身份目录")
	}
	id, err := tlsutil.LoadOrCreateIdentity(cfg.IdentityDir, "relay-server", "hq-IPlauncher-relay")
	if err != nil {
		return nil, errors.New("加载服务端证书失败")
	}
	token := cfg.Token
	salt := cfg.TokenSalt
	hash := cfg.TokenHash
	if len(salt) != 32 || len(hash) != 32 {
		if token == "" {
			token = randomToken()
			if cfg.Logger != nil {
				cfg.Logger.Warnf("未提供访问令牌，已自动生成随机令牌（仅显示一次）")
			}
		}
		salt = make([]byte, 32)
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
		mac := hmac.New(sha256.New, salt)
		mac.Write([]byte(token))
		hash = mac.Sum(nil)
	}
	s := &Server{
		cfg:        cfg,
		id:         id,
		salt:       salt,
		tokenHash:  hash,
		token:      token,
		clients:    make(map[string]*serverSession),
		bySession:  make(map[uint64]*serverSession),
		byTag:      make(map[uint32]*portBinding),
		usedPorts:  make(map[int]string),
		pending:    make(map[string]*pendingVisitor),
		stop:       make(chan struct{}),
		sem:        make(chan struct{}, 64),
		visitorSem: make(chan struct{}, cfg.Limits.MaxVisitorTCP),
		ready:      make(chan struct{}),
		lim:        cfg.Limits,
		history:    make([]HistoryPoint, 0, historyMax),
		limits:     make(map[string]*netx.RateLimiter),
		dataLimits: make(map[string]*netx.RateLimiter),
	}
	s.status = ServerStatus{
		PublicIP:    cfg.PublicIP,
		ControlPort: cfg.ControlPort,
		DataPort:    cfg.DataPort,
		Token:       token,
		PortStart:   cfg.PortStart,
		PortEnd:     cfg.PortEnd,
	}
	return s, nil
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Token 返回本次运行实际使用的明文令牌；使用已保存哈希启动时返回空字符串。
func (s *Server) Token() string { return s.token }

// Ready 在监听端口就绪后关闭。
func (s *Server) Ready() <-chan struct{} { return s.ready }

func (s *Server) logf(format string, args ...any) {
	if s.cfg.Logger != nil {
		s.cfg.Logger.Infof(format, args...)
	}
}

func (s *Server) logError(format string, args ...any) {
	if s.cfg.Logger != nil {
		s.cfg.Logger.Errorf(format, args...)
	}
}

// guard 捕获后台循环中的 panic，避免单个畸形报文导致整个进程退出。
func (s *Server) guard() {
	if r := recover(); r != nil {
		s.logError("中转服务端内部错误：%v", r)
	}
}

// Run 启动控制/数据监听并阻塞到 ctx 结束或 Stop 被调用。
func (s *Server) Run(ctx context.Context) error {
	host := s.cfg.ListenHost
	controlAddr := net.JoinHostPort(host, strconv.Itoa(s.cfg.ControlPort))
	dataAddr := net.JoinHostPort(host, strconv.Itoa(s.cfg.DataPort))

	tlsCfg := tlsutil.ServerConfig(s.id, [32]byte{}, nil)
	ln, err := tls.Listen("tcp", controlAddr, tlsCfg)
	if err != nil {
		return fmt.Errorf("控制端口监听失败: %w", err)
	}
	dln, err := tls.Listen("tcp", dataAddr, tlsCfg)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("数据端口监听失败: %w", err)
	}
	udpAddr := net.JoinHostPort(host, strconv.Itoa(s.cfg.DataPort))
	ua, err := net.ResolveUDPAddr("udp4", udpAddr)
	if err != nil {
		_ = ln.Close()
		_ = dln.Close()
		return errors.New("数据端口地址不合法")
	}
	udpSock, err := net.ListenUDP("udp4", ua)
	if err != nil {
		_ = ln.Close()
		_ = dln.Close()
		return fmt.Errorf("UDP 数据端口监听失败: %w", err)
	}

	s.mu.Lock()
	s.ln, s.dln, s.udpSock = ln, dln, udpSock
	s.closed = false
	s.mu.Unlock()

	if s.cfg.PublicIP == "" {
		ip := detectPublicIP(ctx, s.cfg.STUN)
		s.mu.Lock()
		s.publicIP = ip
		s.cfg.PublicIP = ip
		s.mu.Unlock()
		if ip == "" {
			s.logError("未能自动探测公网地址，请通过 --public-ip 或界面手动填写公网 IP")
		}
	} else {
		s.mu.Lock()
		s.publicIP = s.cfg.PublicIP
		s.mu.Unlock()
	}
	s.setStatus(func(st *ServerStatus) {
		st.Running = true
		st.PublicIP = s.cfg.PublicIP
		st.ControlPort = s.cfg.ControlPort
		st.DataPort = s.cfg.DataPort
		st.Token = s.token
		st.Error = ""
	})
	s.logf("中转服务端已启动：控制端口 %d，数据端口 %d/UDP，公网地址 %s",
		s.cfg.ControlPort, s.cfg.DataPort, s.cfg.PublicIP)
	s.readyOnce.Do(func() { close(s.ready) })

	go s.acceptLoop(ln, false)
	go s.acceptLoop(dln, true)
	go s.udpLoop(udpSock)
	go s.statsLoop()
	go s.pendingLoop()

	select {
	case <-ctx.Done():
	case <-s.stop:
	}
	s.Close()
	return nil
}

func detectPublicIP(ctx context.Context, servers []string) string {
	if len(servers) == 0 {
		servers = config.DefaultSTUN()
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err == nil {
		defer conn.Close()
		for _, srv := range servers {
			res, err := stun.QueryWithSocket(ctx, conn, srv, stun.Options{Timeout: 1200 * time.Millisecond})
			if err == nil && res.Mapped.IsValid() {
				return res.Mapped.Addr().String()
			}
		}
	}
	// 回退：不再硬编码外连探测地址，直接取本机非回环 IPv4（可能是内网地址，由用户显式配置纠正）。
	return firstLocalIPv4()
}

// firstLocalIPv4 返回本机第一个处于启用状态的非回环 IPv4 地址。
func firstLocalIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := ipnet.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsLinkLocalUnicast() {
				return v4.String()
			}
		}
	}
	return ""
}

func (s *Server) setStatus(f func(*ServerStatus)) {
	s.statusMu.Lock()
	f(&s.status)
	s.statusMu.Unlock()
}

// Status 返回服务端状态快照。
// Limits 返回服务端当前实际生效的运行限制（创建时确定，运行期间不变）。
func (s *Server) Limits() ServerLimits { return s.lim }

func (s *Server) Status() ServerStatus {
	st := ServerStatus{}
	s.statusMu.Lock()
	st = s.status
	s.statusMu.Unlock()

	s.mu.Lock()
	st.History = append([]HistoryPoint(nil), s.history...)
	st.Clients = make([]ClientInfo, 0, len(s.clients))
	now := time.Now()
	for _, sess := range s.clients {
		info := ClientInfo{
			ID:          sess.id,
			Name:        sess.name,
			RemoteAddr:  sess.remote,
			ConnectedAt: sess.created.Format("2006-01-02 15:04:05"),
			Duration:    int64(now.Sub(sess.created).Seconds()),
		}
		for _, t := range sess.tunnels {
			stat := TunnelStat{
				ID:       t.id,
				Name:     t.name,
				Conns:    t.conns.Load(),
				BytesIn:  t.bytesIn.Load(),
				BytesOut: t.bytesOut.Load(),
			}
			if len(t.ports) > 0 {
				stat.RemoteStart = t.ports[0].port
				stat.RemoteEnd = t.ports[len(t.ports)-1].port
			}
			info.Tunnels = append(info.Tunnels, stat)
		}
		st.Clients = append(st.Clients, info)
	}
	s.mu.Unlock()
	sort.Slice(st.Clients, func(i, j int) bool { return st.Clients[i].ID < st.Clients[j].ID })
	return st
}

// acceptLoop 接受监听连接；dataPort 为 true 表示数据端口（127 以外由客户端逐连接接入）。
func (s *Server) acceptLoop(ln net.Listener, dataPort bool) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case s.sem <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		go func(c net.Conn) {
			defer func() { <-s.sem }()
			s.handleConn(c, dataPort)
		}(c)
	}
}

func (s *Server) handleConn(c net.Conn, dataPort bool) {
	defer func() {
		if r := recover(); r != nil {
			_ = c.Close()
		}
	}()
	if dataPort {
		// 数据端口的连接是已认证客户端为每条访客转发逐条新建的，不能套用控制端口
		// 40/s 的防扫描限额（大并发下会把正常数据连接误杀），改用宽松限额。
		if !s.allowDataConn(c.RemoteAddr().String()) {
			_ = c.Close()
			return
		}
	} else if !s.allowConn(c.RemoteAddr().String()) {
		_ = c.Close()
		return
	}
	tc, ok := c.(*tls.Conn)
	if !ok {
		_ = c.Close()
		return
	}
	_ = tc.SetDeadline(time.Now().Add(s.lim.HandshakeTimeout))
	var first message
	if err := proto.ReadJSON(tc, &first); err != nil {
		_ = tc.Close()
		return
	}
	_ = tc.SetDeadline(time.Time{})
	switch first.Type {
	case msgHello:
		s.handleControl(tc, &first)
	case msgDataHello:
		s.handleData(tc, &first)
	default:
		_ = tc.Close()
	}
}

// allowConn 对单 IP 的控制端口握手频率做限制，缓解扫描与暴力尝试。
func (s *Server) allowConn(remote string) bool {
	return s.limitPerIP(s.limits, remote, 40, 80)
}

// allowDataConn 对单 IP 的数据通道建连做宽松限速。
// 客户端每新建一条访客 TCP 转发都会从同一个 IP 连一次数据端口，大并发业务
// （例如几十路并发访问）会在控制端口的 40/s 限额下被误杀，因此单独放宽到
// 500/s、突发 1000，仅用于挡住异常洪泛，正常业务不会触发。
func (s *Server) allowDataConn(remote string) bool {
	return s.limitPerIP(s.dataLimits, remote, 500, 1000)
}

func (s *Server) limitPerIP(m map[string]*netx.RateLimiter, remote string, perSecond, burst int) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	l := m[host]
	if l == nil {
		if len(m) > 4096 {
			for k := range m {
				delete(m, k)
			}
		}
		l = netx.NewRateLimiter(perSecond, burst)
		m[host] = l
	}
	return l.Allow()
}

func (s *Server) tokenOK(token string) bool {
	if token == "" {
		return false
	}
	mac := hmac.New(sha256.New, s.salt)
	mac.Write([]byte(token))
	return subtle.ConstantTimeCompare(mac.Sum(nil), s.tokenHash) == 1
}

func (s *Server) handleControl(tc *tls.Conn, hello *message) {
	if hello.Version != ProtocolVersion {
		s.sendAndClose(tc, &message{Type: msgError, Error: "协议版本不匹配"})
		return
	}
	if !s.tokenOK(hello.Token) {
		s.logError("客户端 %s 认证失败", tc.RemoteAddr().String())
		s.sendAndClose(tc, &message{Type: msgError, Error: "认证失败"})
		return
	}
	fp, err := tlsutil.PeerFingerprint(tc.ConnectionState())
	if err != nil {
		_ = tc.Close()
		return
	}
	s.mu.Lock()
	if s.closed || len(s.clients) >= s.lim.MaxClients {
		s.mu.Unlock()
		s.sendAndClose(tc, &message{Type: msgError, Error: "服务端已满，请稍后再试"})
		return
	}
	id, _ := proto.NewID()
	sess := &serverSession{
		id:         id,
		name:       sanitizeName(hello.Name),
		fp:         fp,
		remote:     tc.RemoteAddr().String(),
		conn:       tc,
		created:    time.Now(),
		sessionID:  randomUint64(),
		tunnels:    make(map[string]*tunnelBinding),
		udpQ:       make(chan []byte, 256),
		udpLimiter: netx.NewRateLimiter(s.lim.UDPPacketsPerSec, s.lim.UDPBurst),
		closed:     make(chan struct{}),
	}
	s.clients[id] = sess
	s.bySession[sess.sessionID] = sess
	s.mu.Unlock()

	serverKP, err := aeadchan.NewKeyPair()
	if err != nil {
		s.removeClient(sess)
		return
	}
	serverNonce := make([]byte, 16)
	_, _ = rand.Read(serverNonce)
	pub, err := base64.RawURLEncoding.DecodeString(hello.PublicKey)
	if err != nil || len(pub) != 32 {
		s.removeClient(sess)
		return
	}
	clientNonce, err := base64.RawURLEncoding.DecodeString(hello.Nonce)
	if err != nil || len(clientNonce) != 16 {
		s.removeClient(sess)
		return
	}
	secret, err := serverKP.Shared(pub)
	if err != nil {
		s.removeClient(sess)
		return
	}
	salt := append(append([]byte{}, clientNonce...), serverNonce...)
	c2s, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/relay/c2s")
	if err != nil {
		s.removeClient(sess)
		return
	}
	s2c, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/relay/s2c")
	if err != nil {
		s.removeClient(sess)
		return
	}
	ch, err := aeadchan.NewChannel(&serverUDPEndpoint{s: s, sess: sess}, s2c, c2s)
	if err != nil {
		s.removeClient(sess)
		return
	}
	sess.udp = ch
	sess.udpFrag = frag.New(relayChanTransport{ch: ch}, aeadchan.MaxPlaintext)

	welcome := &message{
		Type:        msgWelcome,
		ClientID:    sess.id,
		SessionID:   sess.sessionID,
		PublicIP:    s.publicIP,
		DataPort:    s.cfg.DataPort,
		ControlPort: s.cfg.ControlPort,
		ServerKey:   base64.RawURLEncoding.EncodeToString(serverKP.Pub),
		ServerNonce: base64.RawURLEncoding.EncodeToString(serverNonce),
	}
	if err := sess.send(welcome); err != nil {
		s.removeClient(sess)
		return
	}
	s.logf("客户端 %s（%s）已连接：%s", sess.id, sess.name, sess.remote)
	go s.udpSessionLoop(sess)
	s.readControl(sess)
}

// sanitizeDisplayName 清洗客户端上报的展示名称：去掉控制字符（含换行）、裁剪首尾空白、
// 截断到 maxRunes 个字符，空值回退到 fallback，避免异常文本进入日志、状态与界面。
func sanitizeDisplayName(name, fallback string, maxRunes int) string {
	out := make([]rune, 0, len([]rune(name)))
	for _, c := range []rune(name) {
		if c < 0x20 || c == 0x7f {
			continue
		}
		out = append(out, c)
	}
	s := strings.TrimSpace(string(out))
	if r := []rune(s); len(r) > maxRunes {
		s = string(r[:maxRunes])
	}
	if s == "" {
		return fallback
	}
	return s
}

// sanitizeName 清洗客户端认证时上报的连接名。
func sanitizeName(name string) string {
	return sanitizeDisplayName(name, "未命名客户端", 32)
}

// sanitizeTunnelName 清洗客户端登记的隧道名，规则与桌面端配置截断（48 字符）保持一致。
func sanitizeTunnelName(name string) string {
	return sanitizeDisplayName(name, "未命名隧道", 48)
}

func randomUint64() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])&0x7fffffffffffffff | 1
}

// pendingStats 是一条待推送的统计快照：隧道列表必须在持有 s.mu 时快照完成，
// 发送动作放到锁外，避免持锁做网络 I/O。
type pendingStats struct {
	sess  *serverSession
	stats []TunnelStat
}

// pushStats 向所有在线客户端推送隧道统计。
// 关键约束：sess.tunnels 只在持有 s.mu 时被增删（addTunnel / dropTunnels），
// 因此遍历 sess.tunnels 必须在同一把锁内完成快照，再在锁外发送；
// 否则客户端重新登记与 3 秒统计 tick 并发时会触发
// "concurrent map iteration and map write"，Go 运行时直接结束整个进程且无法 recover。
func (s *Server) pushStats() {
	s.mu.Lock()
	batch := make([]pendingStats, 0, len(s.clients))
	for _, sess := range s.clients {
		stats := make([]TunnelStat, 0, len(sess.tunnels))
		for _, tb := range sess.tunnels {
			stat := TunnelStat{
				ID:       tb.id,
				Name:     tb.name,
				Conns:    tb.conns.Load(),
				BytesIn:  tb.bytesIn.Load(),
				BytesOut: tb.bytesOut.Load(),
			}
			// tb.ports 在发布到 sess.tunnels 之前已构造完成，此后只读；
			// 在锁内读取可与同一临界区的写入严格互斥。
			if len(tb.ports) > 0 {
				stat.RemoteStart = tb.ports[0].port
				stat.RemoteEnd = tb.ports[len(tb.ports)-1].port
			}
			stats = append(stats, stat)
		}
		batch = append(batch, pendingStats{sess: sess, stats: stats})
	}
	s.mu.Unlock()

	// 锁外逐个发送：slow client 的 10 秒写超时不会阻塞登记/注销路径。
	for _, item := range batch {
		_ = item.sess.send(&message{Type: msgStats, Stats: item.stats})
	}
}

func (s *Server) statsLoop() {
	t := time.NewTicker(HistoryInterval)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.pushStats()
			s.recordHistory()
			s.setStatus(func(st *ServerStatus) {
				st.Running = true
				st.PublicIP = s.cfg.PublicIP
			})
		}
	}
}

// recordHistory 记录一次连接数/流量采样（受 s.mu 保护），保留最近 historyMax 个点。
// statsLoop 每 3 秒调用一次，默认保留约 3 分钟历史供界面绘制趋势。
func (s *Server) recordHistory() {
	s.mu.Lock()
	var conns int64
	var in, out uint64
	for _, sess := range s.clients {
		for _, tb := range sess.tunnels {
			conns += tb.conns.Load()
			in += tb.bytesIn.Load()
			out += tb.bytesOut.Load()
		}
	}
	pt := HistoryPoint{
		Time:     time.Now().Unix(),
		Conns:    conns,
		Clients:  len(s.clients),
		BytesIn:  in,
		BytesOut: out,
	}
	s.history = append(s.history, pt)
	if len(s.history) > historyMax {
		s.history = append([]HistoryPoint(nil), s.history[len(s.history)-historyMax:]...)
	}
	s.mu.Unlock()
}

func (s *Server) pendingLoop() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			now := time.Now()
			var stale []*pendingVisitor
			s.mu.Lock()
			for req, p := range s.pending {
				if now.Sub(p.at) > s.lim.VisitorTimeout+3*time.Second {
					stale = append(stale, p)
					delete(s.pending, req)
				}
			}
			s.mu.Unlock()
			for _, p := range stale {
				_ = p.conn.Close()
			}
		}
	}
}

// Close 停止服务端并关闭全部连接。
func (s *Server) Close() {
	s.stopOnce.Do(func() {
		close(s.stop)
		s.mu.Lock()
		s.closed = true
		ln, dln, udp := s.ln, s.dln, s.udpSock
		sessions := make([]*serverSession, 0, len(s.clients))
		for _, sess := range s.clients {
			sessions = append(sessions, sess)
		}
		s.mu.Unlock()
		if ln != nil {
			_ = ln.Close()
		}
		if dln != nil {
			_ = dln.Close()
		}
		if udp != nil {
			_ = udp.Close()
		}
		for _, sess := range sessions {
			s.dropTunnels(sess)
			sess.close()
		}
		s.setStatus(func(st *ServerStatus) { st.Running = false })
		s.logf("中转服务端已停止")
	})
}
