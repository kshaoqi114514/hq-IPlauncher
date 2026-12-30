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
	"io"
	"net"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"hqip/internal/aeadchan"
	"hqip/internal/config"
	"hqip/internal/frag"
	"hqip/internal/logx"
	"hqip/internal/netx"
	"hqip/internal/proto"
	"hqip/internal/stun"
	"hqip/internal/tlsutil"
)

const (
	maxClients        = 16
	maxPortsPerTunnel = 64
	maxVisitorUDP     = 512
	handshakeTimeout  = 10 * time.Second
	visitorTimeout    = 12 * time.Second
	// maxVisitorTCP 是服务端同时承载的访客 TCP 连接上限，防止公网端口被慢连接耗尽 goroutine/FD。
	maxVisitorTCP = 512
	// visitorIdleTimeout 是访客双向转发链路的空闲超时；任一方向持续有流量会不断续期。
	visitorIdleTimeout = 10 * time.Minute
)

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
	Running     bool         `json:"running"`
	PublicIP    string       `json:"publicIP"`
	ControlPort int          `json:"controlPort"`
	DataPort    int          `json:"dataPort"`
	Token       string       `json:"token"`
	PortStart   int          `json:"portStart"`
	PortEnd     int          `json:"portEnd"`
	Clients     []ClientInfo `json:"clients"`
	Error       string       `json:"error"`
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

	udp     *aeadchan.Channel
	udpFrag *frag.Chan
	udpAddr atomic.Pointer[net.UDPAddr]
	udpQ    chan []byte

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

	mu       sync.Mutex
	visitors map[string]uint32
	byID     map[uint32]*net.UDPAddr
	lastSeen map[uint32]int64
	nextID   uint32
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
	at     time.Time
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
	tunnels   map[string]*tunnelBinding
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
		tunnels:    make(map[string]*tunnelBinding),
		byTag:      make(map[uint32]*portBinding),
		usedPorts:  make(map[int]string),
		pending:    make(map[string]*pendingVisitor),
		stop:       make(chan struct{}),
		sem:        make(chan struct{}, 64),
		visitorSem: make(chan struct{}, maxVisitorTCP),
		ready:      make(chan struct{}),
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
		servers = config.Default().STUN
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
	// 回退：取默认路由网卡的本地地址。
	if c, err := net.DialTimeout("udp4", "8.8.8.8:80", time.Second); err == nil {
		defer c.Close()
		if la, ok := c.LocalAddr().(*net.UDPAddr); ok && la.IP != nil && !la.IP.IsLoopback() {
			return la.IP.String()
		}
	}
	return "127.0.0.1"
}

func (s *Server) setStatus(f func(*ServerStatus)) {
	s.statusMu.Lock()
	f(&s.status)
	s.statusMu.Unlock()
}

// Status 返回服务端状态快照。
func (s *Server) Status() ServerStatus {
	st := ServerStatus{}
	s.statusMu.Lock()
	st = s.status
	s.statusMu.Unlock()

	s.mu.Lock()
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
	_ = tc.SetDeadline(time.Now().Add(handshakeTimeout))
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
	if s.closed || len(s.clients) >= maxClients {
		s.mu.Unlock()
		s.sendAndClose(tc, &message{Type: msgError, Error: "服务端已满，请稍后再试"})
		return
	}
	id, _ := proto.NewID()
	sess := &serverSession{
		id:        id,
		name:      sanitizeName(hello.Name),
		fp:        fp,
		remote:    tc.RemoteAddr().String(),
		conn:      tc,
		created:   time.Now(),
		sessionID: randomUint64(),
		tunnels:   make(map[string]*tunnelBinding),
		udpQ:      make(chan []byte, 256),
		closed:    make(chan struct{}),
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

func sanitizeName(name string) string {
	r := []rune(name)
	if len(r) == 0 {
		return "未命名客户端"
	}
	if len(r) > 32 {
		r = r[:32]
	}
	out := make([]rune, 0, len(r))
	for _, c := range r {
		if c < 0x20 || c == 0x7f {
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return "未命名客户端"
	}
	return string(out)
}

func randomUint64() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])&0x7fffffffffffffff | 1
}

func (s *Server) sendAndClose(c net.Conn, m *message) {
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_ = proto.WriteJSON(c, m)
	_ = c.Close()
}

func (s *Server) readControl(sess *serverSession) {
	defer s.removeClient(sess)
	defer s.guard()
	for {
		var m message
		_ = sess.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		if err := proto.ReadJSON(sess.conn, &m); err != nil {
			return
		}
		switch m.Type {
		case msgRegister:
			s.handleRegister(sess, &m)
		case msgPing:
			if err := sess.send(&message{Type: msgPong}); err != nil {
				return
			}
		case msgDataHello:
			// 数据连接不会走控制通道，忽略。
		default:
			return
		}
	}
}

func (s *Server) handleRegister(sess *serverSession, m *message) {
	if len(m.Tunnels) > proto.MaxTunnels {
		_ = sess.send(&message{Type: msgError, Error: "隧道数量超出上限"})
		return
	}
	s.dropTunnels(sess)
	results := make([]TunnelResult, 0, len(m.Tunnels))
	for _, spec := range m.Tunnels {
		results = append(results, s.addTunnel(sess, spec))
	}
	if err := sess.send(&message{Type: msgRegistered, Result: results}); err != nil {
		return
	}
	s.pushStats()
}

func (s *Server) addTunnel(sess *serverSession, spec TunnelSpec) TunnelResult {
	res := TunnelResult{ID: spec.ID, Name: spec.Name}
	protoName, err := proto.NormalizeProto(spec.Proto)
	if err != nil || spec.ID == "" || len(spec.ID) > 32 {
		res.Error = "隧道参数不合法"
		return res
	}
	if !proto.ValidPort(spec.LocalPort) || !proto.ValidHost(spec.LocalHost) {
		res.Error = "内网地址不合法"
		return res
	}
	start, end := spec.RemoteStart, spec.RemoteEnd
	if start == 0 {
		start = s.cfg.PortStart
	}
	if end == 0 {
		end = start
	}
	if err := proto.ValidatePortRange(start, end); err != nil {
		res.Error = err.Error()
		return res
	}
	if start < s.cfg.PortStart || end > s.cfg.PortEnd {
		res.Error = fmt.Sprintf("外网端口必须在 %d-%d 范围内", s.cfg.PortStart, s.cfg.PortEnd)
		return res
	}
	if end-start+1 > maxPortsPerTunnel {
		res.Error = "单条隧道端口数量超出上限"
		return res
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		res.Error = "服务端已关闭"
		return res
	}
	for p := start; p <= end; p++ {
		if _, used := s.usedPorts[p]; used {
			s.mu.Unlock()
			res.Error = fmt.Sprintf("外网端口 %d 已被占用", p)
			return res
		}
	}
	tb := &tunnelBinding{id: spec.ID, name: spec.Name, spec: spec, sess: sess}
	var created []*portBinding
	rollback := func() {
		for _, pb := range created {
			if pb.tcpLn != nil {
				_ = pb.tcpLn.Close()
			}
			if pb.udpConn != nil {
				_ = pb.udpConn.Close()
			}
			delete(s.usedPorts, pb.port)
			delete(s.byTag, pb.tag)
		}
	}
	host := s.cfg.ListenHost
	for p := start; p <= end; p++ {
		pb := &portBinding{
			port:     p,
			tag:      s.uniqueTagLocked(),
			tunnel:   tb,
			visitors: make(map[string]uint32),
			byID:     make(map[uint32]*net.UDPAddr),
			lastSeen: make(map[uint32]int64),
		}
		if protoName == "tcp" || protoName == "both" {
			ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(p)))
			if err != nil {
				rollback()
				s.mu.Unlock()
				res.Error = fmt.Sprintf("外网端口 %d/TCP 监听失败", p)
				return res
			}
			pb.tcpLn = ln
		}
		if protoName == "udp" || protoName == "both" {
			ua, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, strconv.Itoa(p)))
			if err == nil {
				var uc *net.UDPConn
				uc, err = net.ListenUDP("udp4", ua)
				if err == nil {
					pb.udpConn = uc
				}
			}
			if err != nil {
				rollback()
				s.mu.Unlock()
				res.Error = fmt.Sprintf("外网端口 %d/UDP 监听失败", p)
				return res
			}
		}
		s.usedPorts[p] = spec.ID
		s.byTag[pb.tag] = pb
		created = append(created, pb)
		tb.ports = append(tb.ports, pb)
		res.Ports = append(res.Ports, PortMap{External: p, Tag: pb.tag})
	}
	s.tunnels[spec.ID] = tb
	sess.tunnels[spec.ID] = tb
	s.mu.Unlock()

	for _, pb := range created {
		pb := pb
		if pb.tcpLn != nil {
			go s.acceptVisitorTCP(pb)
		}
		if pb.udpConn != nil {
			go s.udpVisitorLoop(pb)
		}
	}
	res.RemoteStart, res.RemoteEnd = start, end
	s.logf("客户端 %s 登记隧道 %s（%s），外网端口 %d-%d", sess.id, spec.Name, spec.ID, start, end)
	return res
}

func (s *Server) uniqueTagLocked() uint32 {
	for {
		var b [4]byte
		_, _ = rand.Read(b[:])
		tag := binary.BigEndian.Uint32(b[:])
		if tag == 0 {
			continue
		}
		if _, ok := s.byTag[tag]; !ok {
			return tag
		}
	}
}

func (s *Server) dropTunnels(sess *serverSession) {
	s.mu.Lock()
	var drop []*tunnelBinding
	for id, tb := range sess.tunnels {
		drop = append(drop, tb)
		delete(sess.tunnels, id)
		delete(s.tunnels, id)
	}
	var pend []*pendingVisitor
	for req, p := range s.pending {
		if p.tunnel.sess == sess {
			pend = append(pend, p)
			delete(s.pending, req)
		}
	}
	s.mu.Unlock()
	for _, tb := range drop {
		s.closeTunnel(tb)
	}
	for _, p := range pend {
		_ = p.conn.Close()
	}
}

func (s *Server) closeTunnel(tb *tunnelBinding) {
	s.mu.Lock()
	for _, pb := range tb.ports {
		if pb.tcpLn != nil {
			_ = pb.tcpLn.Close()
		}
		if pb.udpConn != nil {
			_ = pb.udpConn.Close()
		}
		delete(s.usedPorts, pb.port)
		delete(s.byTag, pb.tag)
	}
	s.mu.Unlock()
}

func (s *Server) removeClient(sess *serverSession) {
	s.mu.Lock()
	if _, ok := s.clients[sess.id]; !ok {
		s.mu.Unlock()
		return
	}
	delete(s.clients, sess.id)
	delete(s.bySession, sess.sessionID)
	s.mu.Unlock()
	s.dropTunnels(sess)
	sess.close()
	s.logf("客户端 %s 已断开", sess.id)
}

func (s *Server) sessionByID(id uint64) *serverSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bySession[id]
}

func (s *Server) acceptVisitorTCP(pb *portBinding) {
	defer s.guard()
	for {
		vc, err := pb.tcpLn.Accept()
		if err != nil {
			return
		}
		go s.handleVisitorTCP(pb, vc)
	}
}

func (s *Server) handleVisitorTCP(pb *portBinding, vc net.Conn) {
	sess := pb.tunnel.sess
	if sess == nil {
		_ = vc.Close()
		return
	}
	// 全局并发访客上限：满载时直接关闭新连接而不是无限堆积 goroutine。
	select {
	case s.visitorSem <- struct{}{}:
		defer func() { <-s.visitorSem }()
	default:
		_ = vc.Close()
		return
	}
	reqID, err := proto.NewID()
	if err != nil {
		_ = vc.Close()
		return
	}
	p := &pendingVisitor{conn: vc, tunnel: pb.tunnel, port: pb.port, ch: make(chan net.Conn, 1), at: time.Now()}
	s.mu.Lock()
	s.pending[reqID] = p
	s.mu.Unlock()
	if err := sess.send(&message{Type: msgOpen, ReqID: reqID, TunnelID: pb.tunnel.id, Port: pb.port}); err != nil {
		s.removePending(reqID)
		_ = vc.Close()
		return
	}
	select {
	case dc := <-p.ch:
		pb.tunnel.conns.Add(1)
		defer pb.tunnel.conns.Add(-1)
		s.pipe(vc, dc, pb.tunnel)
	case <-time.After(visitorTimeout):
		s.removePending(reqID)
		_ = vc.Close()
	case <-sess.closed:
		s.removePending(reqID)
		_ = vc.Close()
	case <-s.stop:
		s.removePending(reqID)
		_ = vc.Close()
	}
}

func (s *Server) removePending(reqID string) {
	s.mu.Lock()
	delete(s.pending, reqID)
	s.mu.Unlock()
}

func (s *Server) handleData(tc *tls.Conn, m *message) {
	sess := s.sessionByID(m.SessionID)
	if sess == nil {
		_ = tc.Close()
		return
	}
	fp, err := tlsutil.PeerFingerprint(tc.ConnectionState())
	if err != nil || fp != sess.fp {
		_ = tc.Close()
		return
	}
	if m.ReqID == "" {
		_ = tc.Close()
		return
	}
	s.mu.Lock()
	p := s.pending[m.ReqID]
	delete(s.pending, m.ReqID)
	s.mu.Unlock()
	if p == nil {
		_ = tc.Close()
		return
	}
	select {
	case p.ch <- tc:
	default:
		_ = tc.Close()
	}
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// idleConn 在每次读写前刷新截止时间，用于回收长期无流量的访客隧道连接。
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.idle))
	return c.Conn.Read(p)
}

func (c idleConn) Write(p []byte) (int, error) {
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.idle))
	return c.Conn.Write(p)
}

func (s *Server) pipe(visitor, data net.Conn, tb *tunnelBinding) {
	visitor = idleConn{Conn: visitor, idle: visitorIdleTimeout}
	data = idleConn{Conn: data, idle: visitorIdleTimeout}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(data, visitor)
		tb.bytesIn.Add(uint64(n))
		closeWrite(data)
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(visitor, data)
		tb.bytesOut.Add(uint64(n))
		closeWrite(visitor)
	}()
	wg.Wait()
	_ = visitor.Close()
	_ = data.Close()
}

func (pb *portBinding) visitorID(src *net.UDPAddr) uint32 {
	key := src.String()
	pb.mu.Lock()
	defer pb.mu.Unlock()
	if id, ok := pb.visitors[key]; ok {
		pb.lastSeen[id] = time.Now().Unix()
		return id
	}
	if len(pb.visitors) >= maxVisitorUDP {
		// 淘汰最久未活动的会话
		var oldest uint32
		var oldestAt int64 = 1<<62 - 1
		for id, t := range pb.lastSeen {
			if t < oldestAt {
				oldestAt, oldest = t, id
			}
		}
		if oldest != 0 {
			if addr := pb.byID[oldest]; addr != nil {
				delete(pb.visitors, addr.String())
			}
			delete(pb.byID, oldest)
			delete(pb.lastSeen, oldest)
		}
	}
	pb.nextID++
	id := pb.nextID
	cp := *src
	pb.visitors[key] = id
	pb.byID[id] = &cp
	pb.lastSeen[id] = time.Now().Unix()
	return id
}

func (pb *portBinding) visitorAddr(id uint32) *net.UDPAddr {
	pb.mu.Lock()
	defer pb.mu.Unlock()
	return pb.byID[id]
}

func (s *Server) udpVisitorLoop(pb *portBinding) {
	defer s.guard()
	buf := make([]byte, 65535)
	for {
		n, src, err := pb.udpConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		sess := pb.tunnel.sess
		if sess == nil || sess.udpFrag == nil {
			continue
		}
		id := pb.visitorID(src)
		pkt := make([]byte, 8+n)
		binary.BigEndian.PutUint32(pkt[0:], pb.tag)
		binary.BigEndian.PutUint32(pkt[4:], id)
		copy(pkt[8:], buf[:n])
		if err := sess.udpFrag.Send(pkt); err != nil {
			continue
		}
		pb.tunnel.bytesIn.Add(uint64(n))
	}
}

// serverUDPEndpoint 把服务端共享 UDP 套接字适配为单个客户端会话的端点。
type serverUDPEndpoint struct {
	s    *Server
	sess *serverSession
}

func (e *serverUDPEndpoint) SendPacket(p []byte) error {
	addr := e.sess.udpAddr.Load()
	if addr == nil {
		return errors.New("客户端 UDP 地址未知")
	}
	buf := make([]byte, 9+len(p))
	buf[0] = 'U'
	binary.BigEndian.PutUint64(buf[1:], e.sess.sessionID)
	copy(buf[9:], p)
	_, err := e.s.udpSock.WriteToUDP(buf, addr)
	return err
}

func (e *serverUDPEndpoint) ReadPacket(buf []byte, deadline time.Time) (int, error) {
	d := time.Until(deadline)
	if d <= 0 {
		select {
		case p := <-e.sess.udpQ:
			return copy(buf, p), nil
		default:
			return 0, netx.ErrTimeout
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case p := <-e.sess.udpQ:
		return copy(buf, p), nil
	case <-t.C:
		return 0, netx.ErrTimeout
	case <-e.sess.closed:
		return 0, io.EOF
	}
}

func (s *Server) udpLoop(conn *net.UDPConn) {
	defer s.guard()
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 9 || buf[0] != 'U' {
			continue
		}
		sid := binary.BigEndian.Uint64(buf[1:9])
		sess := s.sessionByID(sid)
		if sess == nil {
			continue
		}
		cp := *from
		sess.udpAddr.Store(&cp)
		pkt := make([]byte, n-9)
		copy(pkt, buf[9:n])
		select {
		case sess.udpQ <- pkt:
		default:
		}
	}
}

func (s *Server) udpSessionLoop(sess *serverSession) {
	defer s.guard()
	for {
		if sess.udpFrag == nil {
			return
		}
		pkt, err := sess.udpFrag.Recv(time.Second)
		if err != nil {
			if errors.Is(err, netx.ErrTimeout) {
				select {
				case <-sess.closed:
					return
				default:
					continue
				}
			}
			return
		}
		if len(pkt) < 8 {
			continue
		}
		tag := binary.BigEndian.Uint32(pkt[:4])
		id := binary.BigEndian.Uint32(pkt[4:8])
		s.mu.Lock()
		pb := s.byTag[tag]
		s.mu.Unlock()
		if pb == nil {
			continue
		}
		addr := pb.visitorAddr(id)
		if addr == nil {
			continue
		}
		if _, err := pb.udpConn.WriteToUDP(pkt[8:], addr); err != nil {
			continue
		}
		pb.tunnel.bytesOut.Add(uint64(len(pkt) - 8))
	}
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
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.pushStats()
			s.setStatus(func(st *ServerStatus) {
				st.Running = true
				st.PublicIP = s.cfg.PublicIP
			})
		}
	}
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
				if now.Sub(p.at) > visitorTimeout+3*time.Second {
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
