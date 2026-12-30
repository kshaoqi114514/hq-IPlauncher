// Package app 负责双模式编排、配置持久化、模式互斥与本地管理 API。
package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"hqip/internal/config"
	"hqip/internal/logx"
	"hqip/internal/p2p"
	"hqip/internal/relay"
)

// App 是桌面端的编排核心。
type App struct {
	cfg     *config.Config
	log     *logx.Logger
	dir     string
	cfgPath string
	assets  fs.FS

	mu        sync.Mutex
	active    string
	busy      bool
	message   string
	lastErr   string
	p2p       p2p.Status
	serverSt  relay.ServerStatus
	clientSt  relay.ClientStatus
	serverTok string
	share     *p2p.ShareSession
	access    *p2p.AccessSession
	rs        *relay.Server
	rc        *relay.Client
	rsCancel  context.CancelFunc
	rcCancel  context.CancelFunc
	p2pCancel context.CancelFunc
	closed    bool

	csrf string
	addr string
	url  string
	http *http.Server
	ln   net.Listener

	quit     chan struct{}
	quitOnce sync.Once
}

// ServerView 是界面展示的服务端设置（不含令牌明文）。
type ServerView struct {
	ListenHost  string `json:"listenHost"`
	PublicIP    string `json:"publicIP"`
	ControlPort int    `json:"controlPort"`
	DataPort    int    `json:"dataPort"`
	PortStart   int    `json:"portStart"`
	PortEnd     int    `json:"portEnd"`
	TokenSet    bool   `json:"tokenSet"`
}

// State 是界面轮询的完整状态。
type State struct {
	Version          string             `json:"version"`
	Mode             string             `json:"mode"`
	Role             string             `json:"role"`
	Running          bool               `json:"running"`
	ActiveMode       string             `json:"activeMode"`
	Busy             bool               `json:"busy"`
	Message          string             `json:"message"`
	Error            string             `json:"error"`
	Theme            string             `json:"theme"`
	Accent           string             `json:"accent"`
	ConfigPath       string             `json:"configPath"`
	LogPath          string             `json:"logPath"`
	Tunnels          []config.Tunnel    `json:"tunnels"`
	STUN             []string           `json:"stun"`
	P2P              p2p.Status         `json:"p2p"`
	RelayServer      relay.ServerStatus `json:"relayServer"`
	RelayClient      relay.ClientStatus `json:"relayClient"`
	ServerSettings   ServerView         `json:"serverSettings"`
	ServerToken      string             `json:"serverToken"`
	ShareHost        string             `json:"shareHost"`
	SharePort        int                `json:"sharePort"`
	AccessPort       int                `json:"accessPort"`
	AccessCode       string             `json:"accessCode"`
	RelayServerAddr  string             `json:"relayServerAddr"`
	RelayControlPort int                `json:"relayControlPort"`
	RelayToken       string             `json:"relayToken"`
	RelayServerFP    string             `json:"relayServerFP"`
	CSRF             string             `json:"csrf"`
}

// New 创建应用实例并加载配置。配置损坏时备份并回退到默认配置。
func New(assets fs.FS) (*App, error) {
	dir, err := config.EnsureDir()
	if err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(dir, config.FileName)
	cfg, err := config.LoadOrCreate()
	if err != nil {
		bad := cfgPath + ".bad"
		if _, statErr := os.Stat(cfgPath); statErr == nil {
			_ = os.Rename(cfgPath, bad)
		}
		cfg = config.Default()
		if err := cfg.Save(); err != nil {
			return nil, errors.New("配置文件损坏且无法写入默认配置")
		}
	}
	a := &App{
		cfg:     cfg,
		dir:     dir,
		cfgPath: cfgPath,
		assets:  assets,
		log:     logx.New(dir),
		csrf:    randomToken(24),
		quit:    make(chan struct{}),
	}
	a.log.SetEcho(nil)
	a.p2p = p2p.Status{Phase: p2p.PhaseStopped, NATLabel: "未检测", Message: "尚未开始", Peers: []p2p.PeerInfo{}}
	a.serverSt = relay.ServerStatus{
		Running:     false,
		PublicIP:    cfg.Server.PublicIP,
		ControlPort: cfg.Server.ControlPort,
		DataPort:    cfg.Server.DataPort,
		PortStart:   cfg.Server.PortStart,
		PortEnd:     cfg.Server.PortEnd,
	}
	a.clientSt = relay.ClientStatus{Phase: "idle", Message: "尚未连接"}
	a.log.Infof("hq-IPlauncher %s 启动，配置目录 %s", config.Version, dir)
	return a, nil
}

// Log 返回日志器。
func (a *App) Log() *logx.Logger { return a.log }

// ConfigPath 返回配置文件路径。
func (a *App) ConfigPath() string { return a.cfgPath }

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil
	}
	return b
}

func hmacSHA(salt []byte, text string) []byte {
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(text))
	return mac.Sum(nil)
}

// StartUI 在 127.0.0.1 的随机端口启动本地管理界面。
func (a *App) StartUI() (string, error) {
	if a.assets == nil {
		return "", errors.New("缺少内嵌前端资源")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", a.handleState)
	mux.HandleFunc("/api/mode", a.handleMode)
	mux.HandleFunc("/api/theme", a.handleTheme)
	mux.HandleFunc("/api/accent", a.handleAccent)
	mux.HandleFunc("/api/tunnels", a.handleTunnels)
	mux.HandleFunc("/api/p2p/role", a.handleRole)
	mux.HandleFunc("/api/p2p/share/start", a.handleShareStart)
	mux.HandleFunc("/api/p2p/share/stop", a.handleStop)
	mux.HandleFunc("/api/p2p/share/receipt", a.handleShareReceipt)
	mux.HandleFunc("/api/p2p/access/connect", a.handleAccessConnect)
	mux.HandleFunc("/api/p2p/access/disconnect", a.handleStop)
	mux.HandleFunc("/api/relay/client/start", a.handleRelayClientStart)
	mux.HandleFunc("/api/relay/client/stop", a.handleStop)
	mux.HandleFunc("/api/relay/server/start", a.handleRelayServerStart)
	mux.HandleFunc("/api/relay/server/stop", a.handleStop)
	mux.HandleFunc("/api/stun", a.handleSTUN)
	mux.HandleFunc("/api/logs", a.handleLogs)
	mux.HandleFunc("/api/logs/export", a.handleLogExport)
	mux.HandleFunc("/api/quit", a.handleQuit)
	mux.HandleFunc("/", a.handleStatic)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", errors.New("本地管理端口监听失败")
	}
	a.ln = ln
	a.addr = ln.Addr().String()
	a.url = "http://" + a.addr + "/"
	srv := &http.Server{
		Handler:           a.secure(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	a.http = srv
	go func() {
		_ = srv.Serve(ln)
	}()
	a.log.Infof("本地管理界面：%s", a.url)
	return a.url, nil
}

// URL 返回本地管理界面地址。
func (a *App) URL() string { return a.url }

// Wait 在请求退出时关闭。
func (a *App) Wait() <-chan struct{} { return a.quit }

// RequestQuit 请求退出程序（本地界面点击「退出」时调用）。
func (a *App) RequestQuit() {
	a.quitOnce.Do(func() { close(a.quit) })
}

// Close 停止所有会话并保存配置。
func (a *App) Close() {
	a.stopAll()
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	if a.http != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.http.Shutdown(ctx)
		cancel()
	}
	_ = a.saveConfig()
	a.log.Infof("hq-IPlauncher 已退出")
	a.log.Close()
}

func (a *App) saveConfig() error {
	a.mu.Lock()
	c := *a.cfg
	c.Tunnels = append([]config.Tunnel(nil), a.cfg.Tunnels...)
	c.STUN = append([]string(nil), a.cfg.STUN...)
	err := c.Save()
	a.mu.Unlock()
	if err != nil {
		a.log.Errorf("保存配置失败：%v", err)
	}
	return err
}

func (a *App) setP2P(st p2p.Status) {
	a.mu.Lock()
	a.p2p = st
	a.mu.Unlock()
}

// resetP2PLocked 把 P2P 状态清回“尚未开始”。调用方必须已持有 a.mu。
// 共享端与访问端共用同一份 P2P 状态快照，切换角色或模式时用它清掉残留的
// 失败信息与打洞快照，避免出现在另一角色的面板上。
func (a *App) resetP2PLocked() {
	a.p2p = p2p.Status{Phase: p2p.PhaseStopped, NATLabel: "未检测", Message: "尚未开始", Peers: []p2p.PeerInfo{}}
}

func (a *App) setClient(st relay.ClientStatus) {
	a.mu.Lock()
	a.clientSt = st
	// 首次观察到服务端证书指纹后立即落盘固定（TOFU），后续启动强制校验该指纹；
	// 更换服务端地址时 startRelayClient 会先清空 RelayServerFP 重新学习。
	learned := false
	if a.cfg.RelayServerFP == "" && a.cfg.RelayServer != "" && len(st.ServerFP) == 64 {
		if _, err := hex.DecodeString(st.ServerFP); err == nil {
			a.cfg.RelayServerFP = st.ServerFP
			learned = true
		}
	}
	a.mu.Unlock()
	if learned {
		a.log.Infof("已记录并固定中转服务端证书指纹")
		_ = a.saveConfig()
	}
}

// State 返回当前状态快照。
func (a *App) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := State{
		Version:          config.Version,
		Mode:             a.cfg.Mode,
		Role:             a.cfg.P2PRole,
		Running:          a.active != "",
		ActiveMode:       a.active,
		Busy:             a.busy,
		Message:          a.message,
		Error:            a.lastErr,
		Theme:            a.cfg.Theme,
		Accent:           a.cfg.Accent,
		ConfigPath:       a.cfgPath,
		LogPath:          a.log.Path(),
		Tunnels:          append([]config.Tunnel(nil), a.cfg.Tunnels...),
		STUN:             append([]string(nil), a.cfg.STUN...),
		P2P:              a.p2p,
		RelayServer:      a.serverSt,
		RelayClient:      a.clientSt,
		ServerToken:      a.serverTok,
		ShareHost:        a.cfg.ShareHost,
		SharePort:        a.cfg.SharePort,
		AccessPort:       a.cfg.AccessListenPort,
		AccessCode:       a.cfg.AccessCode,
		RelayServerAddr:  a.cfg.RelayServer,
		RelayControlPort: a.cfg.RelayControlPort,
		RelayToken:       a.cfg.RelayToken,
		RelayServerFP:    a.cfg.RelayServerFP,
		CSRF:             a.csrf,
	}
	if a.share != nil {
		st.P2P = a.share.Status()
	}
	if a.access != nil {
		st.P2P = a.access.Status()
	}
	if a.rs != nil {
		st.RelayServer = a.rs.Status()
	}
	if a.rc != nil {
		st.RelayClient = a.rc.Status()
	}
	st.ServerSettings = ServerView{
		ListenHost:  a.cfg.Server.ListenHost,
		PublicIP:    a.cfg.Server.PublicIP,
		ControlPort: a.cfg.Server.ControlPort,
		DataPort:    a.cfg.Server.DataPort,
		PortStart:   a.cfg.Server.PortStart,
		PortEnd:     a.cfg.Server.PortEnd,
		TokenSet:    a.cfg.Server.TokenHash != "",
	}
	if st.ServerToken == "" && a.rs != nil {
		st.ServerToken = a.rs.Token()
	}
	return st
}

// tokenMaterialLocked 解析或生成服务端令牌材料，调用方必须持有 a.mu。
func (a *App) tokenMaterialLocked(plain string) (hash, salt []byte, shown string, err error) {
	plain = strings.TrimSpace(plain)
	if plain != "" {
		if len(plain) < 8 {
			return nil, nil, "", errors.New("访问令牌至少需要 8 个字符")
		}
		salt = randomBytes(32)
		hash = hmacSHA(salt, plain)
		a.cfg.Server.TokenHash = base64.RawURLEncoding.EncodeToString(hash)
		a.cfg.Server.TokenSalt = base64.RawURLEncoding.EncodeToString(salt)
		return hash, salt, plain, nil
	}
	if a.cfg.Server.TokenHash != "" && a.cfg.Server.TokenSalt != "" {
		h, e1 := base64.RawURLEncoding.DecodeString(a.cfg.Server.TokenHash)
		s, e2 := base64.RawURLEncoding.DecodeString(a.cfg.Server.TokenSalt)
		if e1 == nil && e2 == nil && len(h) == 32 && len(s) == 32 {
			return h, s, "", nil
		}
	}
	plain = randomToken(32)
	salt = randomBytes(32)
	hash = hmacSHA(salt, plain)
	a.cfg.Server.TokenHash = base64.RawURLEncoding.EncodeToString(hash)
	a.cfg.Server.TokenSalt = base64.RawURLEncoding.EncodeToString(salt)
	return hash, salt, plain, nil
}

func (a *App) fail(active string, err error) {
	a.mu.Lock()
	if a.active == active {
		a.active = ""
		a.busy = false
	}
	a.lastErr = err.Error()
	a.mu.Unlock()
	a.log.Errorf("%s 失败：%v", active, err)
}

// guard 捕获会话协程中的 panic，恢复界面状态而不是让进程退出。
func (a *App) guard(where string) {
	if r := recover(); r != nil {
		a.log.Errorf("%s 内部错误：%v", where, r)
		a.mu.Lock()
		if a.active == where {
			a.active = ""
			a.busy = false
		}
		a.lastErr = "内部错误：" + fmt.Sprint(r)
		a.mu.Unlock()
	}
}

func (a *App) stopAll() {
	a.mu.Lock()
	sh, ac, rs, rc := a.share, a.access, a.rs, a.rc
	rsCancel, rcCancel, p2pCancel := a.rsCancel, a.rcCancel, a.p2pCancel
	a.active = ""
	a.busy = false
	a.mu.Unlock()
	if p2pCancel != nil {
		p2pCancel()
	}
	if sh != nil {
		sh.Stop()
	}
	if ac != nil {
		ac.Close()
	}
	if rc != nil {
		rc.Stop()
	}
	if rcCancel != nil {
		rcCancel()
	}
	if rs != nil {
		rs.Close()
	}
	if rsCancel != nil {
		rsCancel()
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
