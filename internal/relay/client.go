package relay

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"hqip/internal/aeadchan"
	"hqip/internal/config"
	"hqip/internal/frag"
	"hqip/internal/logx"
	"hqip/internal/proto"
	"hqip/internal/tlsutil"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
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
	Running   bool           `json:"running"`
	Phase     string         `json:"phase"`
	Message   string         `json:"message"`
	Error     string         `json:"error"`
	Server    string         `json:"server"`
	ServerFP  string         `json:"serverFP"`
	ClientID  string         `json:"clientID"`
	PublicIP  string         `json:"publicIP"`
	Tunnels   []TunnelView   `json:"tunnels"`
	UpdatedAt string         `json:"updatedAt"`
	History   []HistoryPoint `json:"history,omitempty"`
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
	history  []HistoryPoint // 受 mu 保护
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
	st := c.status
	st.History = append([]HistoryPoint(nil), c.status.History...)
	return st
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
		// 新会话的统计计数从 0 开始，清空旧会话历史避免趋势曲线出现虚假断崖。
		c.history = nil
		st.History = nil
	})
	c.logf("已连接到中转服务端 %s，登记隧道 %d 条", addr, len(byID))

	go c.pingLoop(sess)
	go c.udpLoop(sess)
	return c.serveControl(sess)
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
	// 记录趋势采样（与服务端 3 秒统计同频），保留最近 historyMax 个点。
	var conns int64
	var in, out uint64
	for _, v := range c.status.Tunnels {
		conns += v.Conns
		in += v.BytesIn
		out += v.BytesOut
	}
	c.history = append(c.history, HistoryPoint{Time: time.Now().Unix(), Conns: conns, BytesIn: in, BytesOut: out})
	if len(c.history) > historyMax {
		c.history = append([]HistoryPoint(nil), c.history[len(c.history)-historyMax:]...)
	}
	// 拷贝一份给状态快照，避免后续 append 复用底层数组时与旧快照互相影响。
	c.status.History = append([]HistoryPoint(nil), c.history...)
	st := c.status
	c.mu.Unlock()
	if c.cfg.OnUpdate != nil {
		c.cfg.OnUpdate(st)
	}
}
