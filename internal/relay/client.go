package relay

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"hqip/internal/aeadchan"
	"hqip/internal/config"
	"hqip/internal/frag"
	"hqip/internal/logx"
	"hqip/internal/netx"
	"hqip/internal/proto"
	"hqip/internal/tlsutil"
)

// ClientConfig 是中转客户端配置。
type ClientConfig struct {
	ServerAddr  string
	ControlPort int
	Token       string
	ServerFP    string
	Tunnels     []config.Tunnel
	IdentityDir string
	Logger      *logx.Logger
	OnUpdate    func(ClientStatus)
}

// TunnelView 是客户端视角的隧道状态。
type TunnelView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Proto       string `json:"proto"`
	LocalPort   int    `json:"localPort"`
	RemoteStart int    `json:"remoteStart"`
	RemoteEnd   int    `json:"remoteEnd"`
	PublicAddr  string `json:"publicAddr"`
	Conns       int64  `json:"conns"`
	BytesIn     uint64 `json:"bytesIn"`
	BytesOut    uint64 `json:"bytesOut"`
	Error       string `json:"error"`
}

// ClientStatus 是中转客户端状态。
type ClientStatus struct {
	Running   bool         `json:"running"`
	Phase     string       `json:"phase"`
	Message   string       `json:"message"`
	Error     string       `json:"error"`
	Server    string       `json:"server"`
	ServerFP  string       `json:"serverFP"`
	ClientID  string       `json:"clientID"`
	PublicIP  string       `json:"publicIP"`
	Tunnels   []TunnelView `json:"tunnels"`
	UpdatedAt string       `json:"updatedAt"`
}

type clientTunnel struct {
	id          string
	name        string
	proto       string
	localHost   string
	localPort   int
	remoteStart int
	remoteEnd   int
	ports       []PortMap
}

type clientUDPConn struct {
	conn *net.UDPConn
	tag  uint32
	id   uint32
}

// udpRoute 是一个 UDP 外网标签到本机目标端口的映射。
// 端口范围隧道中每个外网端口对应不同标签与本机端口，不能统一落到起始端口。
type udpRoute struct {
	tunnel    *clientTunnel
	localPort int
}

type clientSession struct {
	conn      *tls.Conn
	wmu       sync.Mutex
	clientID  string
	sessionID uint64
	publicIP  string
	dataPort  int
	tunnels   map[string]*clientTunnel
	byTag     map[uint32]udpRoute
	udp       *aeadchan.Channel
	udpFrag   *frag.Chan
	udpConn   *net.UDPConn
	closed    chan struct{}
	closeOnce sync.Once
}

func (s *clientSession) send(m *message) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return proto.WriteJSON(s.conn, m)
}

func (s *clientSession) close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		_ = s.conn.Close()
		if s.udpConn != nil {
			_ = s.udpConn.Close()
		}
	})
}

// Client 是中转客户端。
type Client struct {
	cfg    ClientConfig
	id     *tlsutil.Identity
	status ClientStatus

	mu       sync.Mutex
	cur      *clientSession
	obsFP    [32]byte
	hasFP    bool
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

// NewClient 创建中转客户端。
func NewClient(cfg ClientConfig) (*Client, error) {
	cfg.ServerAddr = strings.TrimSpace(cfg.ServerAddr)
	if !proto.ValidHost(cfg.ServerAddr) {
		return nil, errors.New("服务端地址不合法")
	}
	if cfg.ControlPort < 1 || cfg.ControlPort > 65535 {
		return nil, errors.New("服务端控制端口必须在 1-65535 之间")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("访问令牌不能为空")
	}
	if cfg.IdentityDir == "" {
		return nil, errors.New("缺少身份目录")
	}
	if len(cfg.Tunnels) == 0 {
		return nil, errors.New("至少需要一条启用的隧道")
	}
	identity, err := tlsutil.LoadOrCreateIdentity(cfg.IdentityDir, "relay-client", "hq-IPlauncher-client")
	if err != nil {
		return nil, errors.New("加载客户端证书失败")
	}
	c := &Client{
		cfg:  cfg,
		id:   identity,
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	c.status = ClientStatus{
		Running: false,
		Phase:   "idle",
		Server:  net.JoinHostPort(cfg.ServerAddr, strconv.Itoa(cfg.ControlPort)),
		Message: "尚未连接",
	}
	return c, nil
}

func (c *Client) setStatus(f func(*ClientStatus)) {
	c.mu.Lock()
	f(&c.status)
	st := c.status
	c.mu.Unlock()
	if c.cfg.OnUpdate != nil {
		c.cfg.OnUpdate(st)
	}
}

// Status 返回状态快照。
func (c *Client) Status() ClientStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// ServerFingerprint 返回最近一次观察到的服务端证书指纹。
func (c *Client) ServerFingerprint() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasFP {
		return ""
	}
	return tlsutil.IdentityFPHex(c.obsFP)
}

func (c *Client) logf(format string, args ...any) {
	if c.cfg.Logger != nil {
		c.cfg.Logger.Infof(format, args...)
	}
}

// guard 捕获后台循环中的 panic，避免整个进程退出。
func (c *Client) guard() {
	if r := recover(); r != nil {
		c.logf("中转客户端内部错误：%v", r)
	}
}

func (c *Client) tlsConfig() *tls.Config {
	var pin [32]byte
	if strings.TrimSpace(c.cfg.ServerFP) != "" {
		if p, err := tlsutil.ParsePin(c.cfg.ServerFP); err == nil {
			pin = p
		}
	}
	return tlsutil.ClientConfig(c.id, pin, func(fp [32]byte) error {
		c.mu.Lock()
		c.obsFP = fp
		c.hasFP = true
		c.mu.Unlock()
		return nil
	})
}

func (c *Client) stopped() bool {
	select {
	case <-c.stop:
		return true
	default:
		return false
	}
}

// Stop 停止客户端。
func (c *Client) Stop() {
	c.stopOnce.Do(func() {
		close(c.stop)
		c.mu.Lock()
		cur := c.cur
		c.mu.Unlock()
		if cur != nil {
			cur.close()
		}
	})
}

// markStopped 把状态复位为已停止：Run 退出（用户停止或上下文取消）时调用，
// 避免停止后状态里还残留 connected/connecting。
func (c *Client) markStopped() {
	c.setStatus(func(st *ClientStatus) {
		st.Running = false
		st.Phase = "stopped"
		st.Message = "已停止"
		st.Error = ""
	})
}

// Run 持续运行并自动重连，直到 Stop 或 ctx 结束。
func (c *Client) Run(ctx context.Context) {
	defer close(c.done)
	defer c.markStopped()
	backoff := time.Second
	for {
		if c.stopped() {
			return
		}
		start := time.Now()
		err := c.session(ctx)
		if c.stopped() {
			return
		}
		reason := "连接中断，正在重连…"
		if err != nil {
			reason = "连接失败：" + err.Error()
		}
		c.setStatus(func(st *ClientStatus) {
			st.Running = true
			st.Phase = "reconnecting"
			st.Message = reason
			if err != nil {
				st.Error = err.Error()
			}
		})
		if time.Since(start) > 30*time.Second {
			backoff = time.Second
		} else {
			backoff *= 2
			if backoff > 10*time.Second {
				backoff = 10 * time.Second
			}
		}
		select {
		case <-time.After(backoff):
		case <-c.stop:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (c *Client) session(ctx context.Context) error {
	addr := net.JoinHostPort(c.cfg.ServerAddr, strconv.Itoa(c.cfg.ControlPort))
	c.setStatus(func(st *ClientStatus) {
		st.Running = true
		st.Phase = "connecting"
		st.Message = "正在连接服务端 " + addr
		st.Server = addr
		st.Error = ""
	})
	d := net.Dialer{Timeout: 8 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return errors.New("无法连接服务端 " + addr)
	}
	tc := tls.Client(raw, c.tlsConfig())
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = tc.HandshakeContext(hctx)
	cancel()
	if err != nil {
		_ = raw.Close()
		return errors.New("TLS 握手失败，请确认服务端地址与指纹")
	}
	sess := &clientSession{
		conn:    tc,
		tunnels: make(map[string]*clientTunnel),
		byTag:   make(map[uint32]udpRoute),
		closed:  make(chan struct{}),
	}
	c.mu.Lock()
	c.cur = sess
	c.mu.Unlock()
	defer func() {
		sess.close()
		c.mu.Lock()
		if c.cur == sess {
			c.cur = nil
		}
		c.mu.Unlock()
	}()

	kp, err := aeadchan.NewKeyPair()
	if err != nil {
		return err
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	hello := &message{
		Type:      msgHello,
		Version:   ProtocolVersion,
		Token:     c.cfg.Token,
		Name:      "hq-IPlauncher 客户端",
		FP:        c.id.FPHex(),
		PublicKey: base64.RawURLEncoding.EncodeToString(kp.Pub),
		Nonce:     base64.RawURLEncoding.EncodeToString(nonce),
	}
	if err := sess.send(hello); err != nil {
		return errors.New("发送握手失败")
	}
	_ = tc.SetReadDeadline(time.Now().Add(10 * time.Second))
	var welcome message
	if err := proto.ReadJSON(tc, &welcome); err != nil {
		return errors.New("未收到服务端响应")
	}
	_ = tc.SetReadDeadline(time.Time{})
	if welcome.Type == msgError {
		return errors.New(welcome.Error)
	}
	if welcome.Type != msgWelcome || welcome.SessionID == 0 {
		return errors.New("服务端响应不合法")
	}
	sess.clientID = welcome.ClientID
	sess.sessionID = welcome.SessionID
	sess.publicIP = welcome.PublicIP
	sess.dataPort = welcome.DataPort
	if sess.dataPort == 0 {
		sess.dataPort = c.cfg.ControlPort
	}

	specs := make([]TunnelSpec, 0, len(c.cfg.Tunnels))
	for _, t := range c.cfg.Tunnels {
		if !t.Enabled {
			continue
		}
		specs = append(specs, TunnelSpec{
			ID:          t.ID,
			Name:        t.Name,
			Proto:       t.Proto,
			LocalHost:   t.LocalHost,
			LocalPort:   t.Port,
			RemoteStart: t.RemoteStart,
			RemoteEnd:   t.RemoteEnd,
		})
	}
	if len(specs) == 0 {
		return errors.New("没有启用的隧道")
	}
	if err := sess.send(&message{Type: msgRegister, Tunnels: specs}); err != nil {
		return errors.New("登记隧道失败")
	}
	_ = tc.SetReadDeadline(time.Now().Add(15 * time.Second))
	var reg message
	if err := proto.ReadJSON(tc, &reg); err != nil {
		return errors.New("未收到隧道分配结果")
	}
	_ = tc.SetReadDeadline(time.Time{})
	if reg.Type != msgRegistered {
		return errors.New("服务端未返回隧道分配结果")
	}
	views := make([]TunnelView, 0, len(reg.Result))
	var byID map[string]*clientTunnel = sess.tunnels
	for i, r := range reg.Result {
		if i >= len(specs) {
			break
		}
		spec := specs[i]
		v := TunnelView{
			ID:          r.ID,
			Name:        spec.Name,
			Proto:       spec.Proto,
			LocalPort:   spec.LocalPort,
			RemoteStart: r.RemoteStart,
			RemoteEnd:   r.RemoteEnd,
			Error:       r.Error,
		}
		if r.Error == "" && r.RemoteStart > 0 {
			host := welcome.PublicIP
			if host == "" {
				host = c.cfg.ServerAddr
			}
			if r.RemoteStart == r.RemoteEnd {
				v.PublicAddr = net.JoinHostPort(host, strconv.Itoa(r.RemoteStart))
			} else {
				v.PublicAddr = net.JoinHostPort(host, strconv.Itoa(r.RemoteStart)+"-"+strconv.Itoa(r.RemoteEnd))
			}
			ct := &clientTunnel{
				id:          r.ID,
				name:        spec.Name,
				proto:       spec.Proto,
				localHost:   spec.LocalHost,
				localPort:   spec.LocalPort,
				remoteStart: r.RemoteStart,
				remoteEnd:   r.RemoteEnd,
				ports:       r.Ports,
			}
			byID[r.ID] = ct
			for _, pm := range r.Ports {
				localPort, ok := udpLocalPort(r.RemoteStart, r.RemoteEnd, ct.localPort, pm.External)
				if !ok {
					continue
				}
				sess.byTag[pm.Tag] = udpRoute{tunnel: ct, localPort: localPort}
			}
		}
		views = append(views, v)
	}
	if len(byID) == 0 {
		return errors.New("没有隧道登记成功，请检查外网端口是否被占用")
	}

	hasUDP := false
	for _, t := range byID {
		if t.proto == "udp" || t.proto == "both" {
			hasUDP = true
			break
		}
	}
	if hasUDP {
		if err := c.startUDP(sess, kp, nonce, &welcome); err != nil {
			c.logf("UDP 数据通道初始化失败：%v", err)
		}
	}

	c.mu.Lock()
	if c.status.ServerFP == "" && c.hasFP {
		c.status.ServerFP = tlsutil.IdentityFPHex(c.obsFP)
	}
	c.mu.Unlock()
	c.setStatus(func(st *ClientStatus) {
		st.Running = true
		st.Phase = "connected"
		st.Message = "已连接，访客可直接访问外网地址"
		st.Error = ""
		st.ClientID = sess.clientID
		st.PublicIP = sess.publicIP
		st.Tunnels = views
		st.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	})
	c.logf("已连接到中转服务端 %s，登记隧道 %d 条", addr, len(byID))

	go c.pingLoop(sess)
	go c.udpLoop(sess)
	return c.serveControl(sess)
}

func randRead(b []byte) (int, error) {
	return rand.Read(b)
}

func (c *Client) serveControl(sess *clientSession) error {
	defer c.guard()
	for {
		_ = sess.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		var m message
		if err := proto.ReadJSON(sess.conn, &m); err != nil {
			return errors.New("控制连接已断开")
		}
		switch m.Type {
		case msgOpen:
			go c.handleOpen(sess, &m)
		case msgStats:
			c.applyStats(&m)
		case msgPong:
		case msgError:
			if m.Error == "" {
				m.Error = "服务端返回错误"
			}
			return errors.New(m.Error)
		default:
			return errors.New("收到未知控制消息")
		}
	}
}

func (c *Client) pingLoop(sess *clientSession) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-sess.closed:
			return
		case <-t.C:
			if err := sess.send(&message{Type: msgPing}); err != nil {
				return
			}
		}
	}
}

func (c *Client) applyStats(m *message) {
	c.mu.Lock()
	byID := map[string]TunnelStat{}
	for _, s := range m.Stats {
		byID[s.ID] = s
	}
	for i := range c.status.Tunnels {
		v := &c.status.Tunnels[i]
		if s, ok := byID[v.ID]; ok {
			v.Conns = s.Conns
			v.BytesIn = s.BytesIn
			v.BytesOut = s.BytesOut
		}
	}
	c.status.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	st := c.status
	c.mu.Unlock()
	if c.cfg.OnUpdate != nil {
		c.cfg.OnUpdate(st)
	}
}

func (c *Client) handleOpen(sess *clientSession, m *message) {
	t := sess.tunnels[m.TunnelID]
	if t == nil {
		return
	}
	// 外网端口必须落在登记时声明的 [remoteStart, remoteEnd] 内，
	// 防止被控服务端用越界端口让客户端连接范围外的本机服务。
	localPort, ok := udpLocalPort(t.remoteStart, t.remoteEnd, t.localPort, m.Port)
	if !ok {
		c.logf("服务端请求的外网端口 %d 超出隧道范围 %d-%d", m.Port, t.remoteStart, t.remoteEnd)
		return
	}
	target := net.JoinHostPort(t.localHost, strconv.Itoa(localPort))
	svc, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		c.logf("无法连接本机服务 %s：%v", target, err)
		return
	}
	dc, err := c.dialData(sess, m)
	if err != nil {
		_ = svc.Close()
		c.logf("数据通道建立失败：%v", err)
		return
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(dc, svc)
		closeWrite(dc)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(svc, dc)
		closeWrite(svc)
	}()
	wg.Wait()
	_ = svc.Close()
	_ = dc.Close()
}

// dialData 优先使用独立数据端口，失败时回退到控制端口（服务端按首帧区分）。
func (c *Client) dialData(sess *clientSession, m *message) (net.Conn, error) {
	host := c.cfg.ServerAddr
	candidates := []string{
		net.JoinHostPort(host, strconv.Itoa(sess.dataPort)),
		net.JoinHostPort(host, strconv.Itoa(c.cfg.ControlPort)),
	}
	var lastErr error = errors.New("数据通道不可用")
	seen := map[string]bool{}
	for _, addr := range candidates {
		if seen[addr] {
			continue
		}
		seen[addr] = true
		raw, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err != nil {
			lastErr = err
			continue
		}
		tc := tls.Client(raw, c.tlsConfig())
		_ = tc.SetDeadline(time.Now().Add(6 * time.Second))
		if err := tc.Handshake(); err != nil {
			_ = raw.Close()
			lastErr = err
			continue
		}
		_ = tc.SetDeadline(time.Time{})
		msg := &message{Type: msgDataHello, SessionID: sess.sessionID, ReqID: m.ReqID, TunnelID: m.TunnelID}
		if err := proto.WriteJSON(tc, msg); err != nil {
			_ = tc.Close()
			lastErr = err
			continue
		}
		return tc, nil
	}
	return nil, lastErr
}

func (c *Client) startUDP(sess *clientSession, kp *aeadchan.KeyPair, nonce []byte, welcome *message) error {
	serverPub, err := base64.RawURLEncoding.DecodeString(welcome.ServerKey)
	if err != nil || len(serverPub) != 32 {
		return errors.New("服务端公钥不合法")
	}
	serverNonce, err := base64.RawURLEncoding.DecodeString(welcome.ServerNonce)
	if err != nil || len(serverNonce) != 16 {
		return errors.New("服务端 nonce 不合法")
	}
	secret, err := kp.Shared(serverPub)
	if err != nil {
		return err
	}
	salt := append(append([]byte{}, nonce...), serverNonce...)
	c2s, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/relay/c2s")
	if err != nil {
		return err
	}
	s2c, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/relay/s2c")
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(c.cfg.ServerAddr, strconv.Itoa(sess.dataPort))
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	conn, err := net.DialUDP("udp4", nil, ua)
	if err != nil {
		return err
	}
	ep := &clientUDPEndpoint{conn: conn, sid: sess.sessionID}
	ch, err := aeadchan.NewChannel(ep, c2s, s2c)
	if err != nil {
		_ = conn.Close()
		return err
	}
	sess.udp = ch
	sess.udpFrag = frag.New(relayChanTransport{ch: ch}, aeadchan.MaxPlaintext)
	sess.udpConn = conn
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		_ = ch.Send(nil)
		for {
			select {
			case <-sess.closed:
				return
			case <-t.C:
				if err := ch.Send(nil); err != nil {
					return
				}
			}
		}
	}()
	return nil
}

type clientUDPEndpoint struct {
	conn *net.UDPConn
	sid  uint64
}

func (e *clientUDPEndpoint) SendPacket(p []byte) error {
	buf := make([]byte, 9+len(p))
	buf[0] = 'U'
	binary.BigEndian.PutUint64(buf[1:], e.sid)
	copy(buf[9:], p)
	_, err := e.conn.Write(buf)
	return err
}

func (e *clientUDPEndpoint) ReadPacket(buf []byte, deadline time.Time) (int, error) {
	_ = e.conn.SetReadDeadline(deadline)
	tmp := make([]byte, 2048)
	for {
		n, err := e.conn.Read(tmp)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return 0, netx.ErrTimeout
			}
			return 0, err
		}
		if n < 9 || tmp[0] != 'U' || binary.BigEndian.Uint64(tmp[1:9]) != e.sid {
			continue
		}
		return copy(buf, tmp[9:n]), nil
	}
}

func (c *Client) udpLoop(sess *clientSession) {
	defer c.guard()
	if sess.udpFrag == nil {
		return
	}
	type key struct {
		tag uint32
		id  uint32
	}
	conns := make(map[key]*clientUDPConn)
	var mu sync.Mutex
	for {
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
		k := key{tag: tag, id: id}
		mu.Lock()
		uc := conns[k]
		if uc == nil {
			route, ok := sess.byTag[tag]
			if !ok || route.tunnel == nil {
				mu.Unlock()
				continue
			}
			target := net.JoinHostPort(route.tunnel.localHost, strconv.Itoa(route.localPort))
			raddr, err := net.ResolveUDPAddr("udp", target)
			if err != nil {
				mu.Unlock()
				continue
			}
			conn, err := net.DialUDP("udp", nil, raddr)
			if err != nil {
				mu.Unlock()
				continue
			}
			uc = &clientUDPConn{conn: conn, tag: tag, id: id}
			conns[k] = uc
			go func(k key, uc *clientUDPConn) {
				buf := make([]byte, 65535)
				for {
					_ = uc.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
					n, err := uc.conn.Read(buf)
					if err != nil {
						break
					}
					out := make([]byte, 8+n)
					binary.BigEndian.PutUint32(out[0:], uc.tag)
					binary.BigEndian.PutUint32(out[4:], uc.id)
					copy(out[8:], buf[:n])
					if err := sess.udpFrag.Send(out); err != nil {
						break
					}
				}
				mu.Lock()
				delete(conns, k)
				mu.Unlock()
				_ = uc.conn.Close()
			}(k, uc)
		}
		mu.Unlock()
		_, _ = uc.conn.Write(pkt[8:])
	}
}

// udpLocalPort 按端口偏移把外网端口换算成本机端口：
// 外网端口必须落在 [remoteStart, remoteEnd] 内，且换算结果必须在合法端口范围内。
func udpLocalPort(remoteStart, remoteEnd, localPort, external int) (int, bool) {
	if external < remoteStart || external > remoteEnd {
		return 0, false
	}
	port := localPort + (external - remoteStart)
	if port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

// relayChanTransport 把 aeadchan.Channel 适配为 frag.Transport。
type relayChanTransport struct {
	ch *aeadchan.Channel
}

func (t relayChanTransport) Send(p []byte) error { return t.ch.Send(p) }

func (t relayChanTransport) Recv(timeout time.Duration) ([]byte, error) {
	return t.ch.Recv(time.Now().Add(timeout))
}
