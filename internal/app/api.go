package app

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hqip/internal/config"
	"hqip/internal/p2p"
	"hqip/internal/proto"
	"hqip/internal/relay"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOK(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]any{"ok": true}) }

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	if r.Method != http.MethodPost {
		return errors.New("请求方法不允许")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("请求内容不合法")
	}
	return nil
}

// secure 添加安全响应头，并强制管理接口只接受本机来源。
func (a *App) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy",
			"default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; "+
				"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != http.MethodGet && !a.checkCSRF(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) checkCSRF(w http.ResponseWriter, r *http.Request) bool {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-HQ-Token")), []byte(a.csrf)) != 1 {
		writeErr(w, http.StatusForbidden, "请求校验失败，请刷新页面后重试")
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+a.addr {
		writeErr(w, http.StatusForbidden, "请求来源不合法")
		return false
	}
	return true
}

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	writeJSON(w, http.StatusOK, a.State())
}

func (a *App) handleMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Mode != "p2p" && req.Mode != "relay" {
		writeErr(w, http.StatusBadRequest, "模式不合法")
		return
	}
	a.mu.Lock()
	if a.active != "" {
		a.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
		return
	}
	if a.cfg.Mode != req.Mode {
		// P2P 状态只有一份：切换模式时清掉上一次会话残留的失败信息与打洞快照。
		a.resetP2PLocked()
	}
	a.cfg.Mode = req.Mode
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleTheme(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Theme string `json:"theme"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Theme != "dark" && req.Theme != "light" {
		writeErr(w, http.StatusBadRequest, "主题不合法")
		return
	}
	a.mu.Lock()
	a.cfg.Theme = req.Theme
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleAccent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Accent string `json:"accent"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	switch req.Accent {
	case "indigo", "violet", "cyan", "green", "orange", "red":
	default:
		writeErr(w, http.StatusBadRequest, "强调色不合法")
		return
	}
	a.mu.Lock()
	a.cfg.Accent = req.Accent
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleRole(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Role string `json:"role"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Role != "share" && req.Role != "access" {
		writeErr(w, http.StatusBadRequest, "角色不合法")
		return
	}
	a.mu.Lock()
	if a.active != "" {
		a.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
		return
	}
	if a.cfg.P2PRole != req.Role {
		// 共享端与访问端共用同一份 P2P 状态快照：切换角色时清空上一角色遗留的
		// 失败信息（error / 打洞轮次 / NAT 类型等），避免在另一角色面板上误显示。
		a.resetP2PLocked()
	}
	a.cfg.P2PRole = req.Role
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleTunnels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.mu.Lock()
		list := append([]config.Tunnel(nil), a.cfg.Tunnels...)
		a.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"tunnels": list})
	case http.MethodPost:
		var t config.Tunnel
		if err := decodeBody(w, r, &t); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		a.mu.Lock()
		if a.active != "" {
			a.mu.Unlock()
			writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
			return
		}
		if err := t.Normalize(); err != nil {
			a.mu.Unlock()
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if t.ID == "" {
			id, err := proto.NewID()
			if err != nil {
				a.mu.Unlock()
				writeErr(w, http.StatusInternalServerError, "生成隧道 ID 失败")
				return
			}
			t.ID = id
		}
		idx := a.cfg.FindTunnel(t.ID)
		if idx >= 0 {
			a.cfg.Tunnels[idx] = t
		} else {
			if len(a.cfg.Tunnels) >= proto.MaxTunnels {
				a.mu.Unlock()
				writeErr(w, http.StatusBadRequest, "隧道数量已达上限（32 条）")
				return
			}
			a.cfg.Tunnels = append(a.cfg.Tunnels, t)
		}
		a.mu.Unlock()
		if err := a.saveConfig(); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存配置失败")
			return
		}
		a.log.Infof("已保存隧道：%s（%s）", t.Name, t.ID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tunnel": t})
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			writeErr(w, http.StatusBadRequest, "缺少隧道 ID")
			return
		}
		a.mu.Lock()
		if a.active != "" {
			a.mu.Unlock()
			writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
			return
		}
		idx := a.cfg.FindTunnel(id)
		if idx < 0 {
			a.mu.Unlock()
			writeErr(w, http.StatusNotFound, "隧道不存在")
			return
		}
		name := a.cfg.Tunnels[idx].Name
		a.cfg.Tunnels = append(a.cfg.Tunnels[:idx], a.cfg.Tunnels[idx+1:]...)
		a.mu.Unlock()
		if err := a.saveConfig(); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存配置失败")
			return
		}
		a.log.Infof("已删除隧道：%s", name)
		writeOK(w)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
	}
}

func (a *App) handleShareStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TunnelID string `json:"tunnelId"`
		Port     int    `json:"port"`
		Proto    string `json:"proto"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.startShare(req.TunnelID, req.Port, req.Proto); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w)
}

func (a *App) handleAccessConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
		Port int    `json:"port"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.startAccess(strings.TrimSpace(req.Code), req.Port); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w)
}

// handleShareReceipt 接受访问端回传的回执码（HQ2-），让共享端向访问端主动打洞。
// 适用于双方都在端口受限 NAT 之后、访问端界面已进入“等待回执”阶段的场景。
func (a *App) handleShareReceipt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Receipt string `json:"receipt"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.mu.Lock()
	share := a.share
	a.mu.Unlock()
	if share == nil {
		writeErr(w, http.StatusBadRequest, "共享端未在运行")
		return
	}
	if err := share.ApplyReceipt(strings.TrimSpace(req.Receipt)); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w)
}

func (a *App) handleRelayClientStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Server string `json:"server"`
		Port   int    `json:"port"`
		Token  string `json:"token"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.startRelayClient(strings.TrimSpace(req.Server), req.Port, strings.TrimSpace(req.Token)); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w)
}

func (a *App) handleRelayServerStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PublicIP    string `json:"publicIP"`
		ControlPort int    `json:"controlPort"`
		DataPort    int    `json:"dataPort"`
		Token       string `json:"token"`
		PortStart   int    `json:"portStart"`
		PortEnd     int    `json:"portEnd"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.startRelayServer(req.PublicIP, req.ControlPort, req.DataPort, req.Token, req.PortStart, req.PortEnd); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w)
}

func (a *App) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	a.stopAll()
	a.mu.Lock()
	a.p2p = p2p.Status{Phase: p2p.PhaseStopped, NATLabel: a.p2p.NATLabel, Message: "已停止", Peers: []p2p.PeerInfo{}}
	// 中转客户端随 stopAll 停止：立即把状态置为已停止，避免 /stop 刚返回时
	// 状态里还残留 connected / connecting（随后 client.Run 退出也会再次写入 stopped）。
	if a.clientSt.Phase != "idle" && a.clientSt.Phase != "stopped" {
		a.clientSt.Running = false
		a.clientSt.Phase = "stopped"
		a.clientSt.Message = "已停止"
		a.clientSt.Error = ""
	}
	a.lastErr = ""
	a.mu.Unlock()
	writeOK(w)
}

func (a *App) handleSTUN(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	var req struct {
		Servers []string `json:"servers"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Servers) == 0 || len(req.Servers) > 16 {
		writeErr(w, http.StatusBadRequest, "STUN 服务器数量必须在 1-16 之间")
		return
	}
	clean := make([]string, 0, len(req.Servers))
	for _, s := range req.Servers {
		s = strings.TrimSpace(s)
		if err := proto.ValidAddr(s); err != nil {
			writeErr(w, http.StatusBadRequest, "STUN 服务器地址不合法："+s)
			return
		}
		clean = append(clean, s)
	}
	a.mu.Lock()
	if a.active != "" {
		a.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
		return
	}
	a.cfg.STUN = clean
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleLogs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"entries": a.log.Entries(),
			"path":    a.log.Path(),
		})
	case http.MethodDelete:
		_ = a.log.Clear()
		writeOK(w)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
	}
}

func (a *App) handleLogExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="hq-iplauncher-log.txt"`)
	_, _ = a.log.WriteTo(w)
}

func (a *App) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	writeOK(w)
	go func() {
		time.Sleep(200 * time.Millisecond)
		a.RequestQuit()
	}()
}

func (a *App) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	name := ""
	switch r.URL.Path {
	case "/", "/index.html":
		name = "index.html"
	case "/app.css":
		name = "app.css"
	case "/app.js":
		name = "app.js"
	default:
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(a.assets, name)
	if err != nil {
		http.Error(w, "资源缺失", http.StatusInternalServerError)
		return
	}
	switch name {
	case "index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "app.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case "app.js":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	}
	_, _ = w.Write(data)
}

// startShare 启动 P2P 共享端（异步探测 NAT）。
func (a *App) startShare(tunnelID string, port int, protoName string) error {
	p, err := proto.NormalizeProto(protoName)
	if err != nil {
		return err
	}
	if !proto.ValidPort(port) {
		return errors.New("本机端口必须在 1-65535 之间")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("程序正在退出")
	}
	if a.active != "" {
		a.mu.Unlock()
		return errors.New("请先停止当前运行的模式")
	}
	idx := a.cfg.FindTunnel(tunnelID)
	if idx < 0 {
		a.mu.Unlock()
		return errors.New("请选择有效的隧道")
	}
	host := a.cfg.Tunnels[idx].LocalHost
	if host == "" {
		host = "127.0.0.1"
	}
	a.cfg.Tunnels[idx].Port = port
	a.cfg.Tunnels[idx].Proto = p
	a.cfg.Tunnels[idx].PortMode = "single"
	a.cfg.Tunnels[idx].PortStart, a.cfg.Tunnels[idx].PortEnd = port, port
	a.cfg.SharePort = port
	a.cfg.ShareHost = host
	a.cfg.P2PRole = "share"
	a.active = "p2p-share"
	a.busy = true
	a.lastErr = ""
	a.p2p = p2p.Status{Phase: p2p.PhasePreparing, Message: "正在探测 NAT 并收集候选地址…", NATLabel: "探测中", Peers: []p2p.PeerInfo{}}
	stun := append([]string(nil), a.cfg.STUN...)
	ctx, cancel := context.WithCancel(context.Background())
	a.p2pCancel = cancel
	a.mu.Unlock()
	_ = a.saveConfig()

	go func() {
		defer a.guard("p2p-share")
		sess, err := p2p.StartShare(ctx, p2p.ShareConfig{
			LocalHost: host,
			LocalPort: port,
			Proto:     p,
			STUN:      stun,
			Logger:    a.log,
			OnUpdate:  a.setP2P,
		})
		if err != nil {
			cancel()
			// 用户在“准备中”（NAT 探测/收集候选）阶段主动停止：收敛为已停止，不显示成错误。
			if ctx.Err() != nil {
				a.mu.Lock()
				a.p2p = p2p.Status{Phase: p2p.PhaseStopped, NATLabel: "未检测", Message: "已停止", Peers: []p2p.PeerInfo{}}
				if a.active == "p2p-share" {
					a.active = ""
					a.busy = false
				}
				a.mu.Unlock()
				return
			}
			a.fail("p2p-share", err)
			// 共享端同步启动失败时同样没有会话与 OnUpdate 回调，避免状态停留在 preparing。
			a.mu.Lock()
			a.p2p.Phase = p2p.PhaseError
			a.p2p.Message = "启动失败"
			a.p2p.Error = err.Error()
			a.mu.Unlock()
			return
		}
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			sess.Stop()
			return
		}
		a.share = sess
		a.busy = false
		a.p2p = sess.Status()
		a.mu.Unlock()
		<-sess.Done()
		final := sess.Status()
		a.mu.Lock()
		a.p2p = final
		if a.share == sess {
			a.share = nil
		}
		if a.active == "p2p-share" {
			a.active = ""
			a.busy = false
		}
		a.p2pCancel = nil
		a.mu.Unlock()
		cancel()
	}()
	return nil
}

// startAccess 启动 P2P 访问端。
func (a *App) startAccess(code string, port int) error {
	if code == "" {
		return errors.New("请粘贴连接码")
	}
	if !proto.ValidPort(port) {
		return errors.New("本机监听端口必须在 1-65535 之间")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("程序正在退出")
	}
	if a.active != "" {
		a.mu.Unlock()
		return errors.New("请先停止当前运行的模式")
	}
	a.cfg.AccessCode = code
	a.cfg.AccessListenPort = port
	a.cfg.P2PRole = "access"
	a.active = "p2p-access"
	a.busy = true
	a.lastErr = ""
	a.p2p = p2p.Status{Phase: p2p.PhaseConnecting, Message: "正在解析连接码…", Peers: []p2p.PeerInfo{}}
	stun := append([]string(nil), a.cfg.STUN...)
	ctx, cancel := context.WithCancel(context.Background())
	a.p2pCancel = cancel
	a.mu.Unlock()
	_ = a.saveConfig()

	sess, err := p2p.ConnectAccess(ctx, p2p.AccessConfig{
		Code:       code,
		ListenHost: "127.0.0.1",
		ListenPort: port,
		STUN:       stun,
		Logger:     a.log,
		OnUpdate:   a.setP2P,
	})
	if err != nil {
		cancel()
		a.fail("p2p-access", err)
		// 同步失败（坏码、已过期、证书指纹/端口不合法、本机端口被占用等）不会创建会话，
		// 也就不会有 OnUpdate 回调；这里必须把状态从“正在解析连接码…”改为 error，
		// 否则界面会一直停留在 connecting。
		a.mu.Lock()
		a.p2p.Phase = p2p.PhaseError
		a.p2p.Message = "连接失败"
		a.p2p.Error = err.Error()
		a.mu.Unlock()
		return err
	}
	a.mu.Lock()
	a.access = sess
	a.busy = false
	a.p2p = sess.Status()
	a.mu.Unlock()
	go func() {
		defer a.guard("p2p-access")
		<-sess.Done()
		final := sess.Status()
		a.mu.Lock()
		a.p2p = final
		if a.access == sess {
			a.access = nil
		}
		if a.active == "p2p-access" {
			a.active = ""
			a.busy = false
		}
		a.p2pCancel = nil
		a.mu.Unlock()
		cancel()
	}()
	return nil
}

// startRelayClient 启动中转客户端并自动重连。
func (a *App) startRelayClient(server string, port int, token string) error {
	if !proto.ValidHost(server) {
		return errors.New("服务端地址不合法")
	}
	if !proto.ValidPort(port) {
		return errors.New("服务端控制端口必须在 1-65535 之间")
	}
	if token == "" {
		return errors.New("访问令牌不能为空")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("程序正在退出")
	}
	if a.active != "" {
		a.mu.Unlock()
		return errors.New("请先停止当前运行的模式")
	}
	var tunnels []config.Tunnel
	for _, t := range a.cfg.Tunnels {
		if t.Enabled {
			tunnels = append(tunnels, t)
		}
	}
	if len(tunnels) == 0 {
		a.mu.Unlock()
		return errors.New("请至少启用一条隧道")
	}
	if server != a.cfg.RelayServer {
		a.cfg.RelayServerFP = ""
	}
	a.cfg.RelayServer = server
	a.cfg.RelayControlPort = port
	a.cfg.RelayToken = token
	a.cfg.Mode = "relay"
	a.active = "relay-client"
	a.busy = true
	a.lastErr = ""
	a.clientSt = relay.ClientStatus{
		Phase:   "connecting",
		Message: "正在连接服务端…",
		Server:  net.JoinHostPort(server, strconv.Itoa(port)),
	}
	fp := a.cfg.RelayServerFP
	dir := a.dir
	a.mu.Unlock()
	_ = a.saveConfig()

	client, err := relay.NewClient(relay.ClientConfig{
		ServerAddr:  server,
		ControlPort: port,
		Token:       token,
		ServerFP:    fp,
		Tunnels:     tunnels,
		IdentityDir: dir,
		Logger:      a.log,
		OnUpdate:    a.setClient,
	})
	if err != nil {
		a.fail("relay-client", err)
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.rc = client
	a.rcCancel = cancel
	a.busy = false
	a.clientSt = client.Status()
	a.mu.Unlock()
	go func() {
		defer a.guard("relay-client")
		client.Run(ctx)
		final := client.Status()
		a.mu.Lock()
		a.clientSt = final
		if a.rc == client {
			a.rc = nil
		}
		if a.active == "relay-client" {
			a.active = ""
			a.busy = false
		}
		a.rcCancel = nil
		a.mu.Unlock()
		cancel()
	}()
	return nil
}

// startRelayServer 启动中转服务端（异步等待监听就绪）。
func (a *App) startRelayServer(publicIP string, controlPort, dataPort int, token string, portStart, portEnd int) error {
	if !proto.ValidPort(controlPort) || controlPort < 100 {
		return errors.New("控制端口必须在 100-65535 之间")
	}
	if !proto.ValidPort(dataPort) || dataPort < 100 {
		return errors.New("数据端口必须在 100-65535 之间")
	}
	if dataPort == controlPort {
		return errors.New("数据端口不能与控制端口相同")
	}
	if !proto.ValidPort(portStart) || !proto.ValidPort(portEnd) || portStart < 100 || portStart > portEnd {
		return errors.New("隧道端口范围必须在 100-65535 之间")
	}
	publicIP = strings.TrimSpace(publicIP)
	if publicIP != "" && !proto.ValidHost(publicIP) {
		return errors.New("公网 IP 格式不合法")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("程序正在退出")
	}
	if a.active != "" {
		a.mu.Unlock()
		return errors.New("请先停止当前运行的模式")
	}
	hash, salt, shown, err := a.tokenMaterialLocked(token)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	a.cfg.Server.PublicIP = publicIP
	a.cfg.Server.ControlPort = controlPort
	a.cfg.Server.DataPort = dataPort
	a.cfg.Server.PortStart = portStart
	a.cfg.Server.PortEnd = portEnd
	a.cfg.Mode = "relay"
	a.active = "relay-server"
	a.busy = true
	a.lastErr = ""
	a.serverTok = shown
	a.serverSt = relay.ServerStatus{
		Running:     false,
		PublicIP:    publicIP,
		ControlPort: controlPort,
		DataPort:    dataPort,
		PortStart:   portStart,
		PortEnd:     portEnd,
	}
	dir := a.dir
	stun := append([]string(nil), a.cfg.STUN...)
	a.mu.Unlock()
	_ = a.saveConfig()

	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost:  "0.0.0.0",
		ControlPort: controlPort,
		DataPort:    dataPort,
		PublicIP:    publicIP,
		TokenHash:   hash,
		TokenSalt:   salt,
		PortStart:   portStart,
		PortEnd:     portEnd,
		STUN:        stun,
		IdentityDir: dir,
		Logger:      a.log,
	})
	if err != nil {
		a.fail("relay-server", err)
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.rs = srv
	a.rsCancel = cancel
	a.mu.Unlock()
	go func() {
		defer a.guard("relay-server")
		errCh := make(chan error, 1)
		go func() { errCh <- srv.Run(ctx) }()
		select {
		case err := <-errCh:
			a.mu.Lock()
			if a.rs == srv {
				a.rs = nil
			}
			if a.active == "relay-server" {
				a.active = ""
				a.busy = false
			}
			a.serverSt = srv.Status()
			a.rsCancel = nil
			a.mu.Unlock()
			if err != nil {
				a.fail("relay-server", err)
			}
			return
		case <-srv.Ready():
		}
		a.mu.Lock()
		a.busy = false
		a.serverSt = srv.Status()
		if tok := srv.Token(); tok != "" {
			a.serverTok = tok
		}
		a.mu.Unlock()
		<-errCh
		final := srv.Status()
		a.mu.Lock()
		a.serverSt = final
		if a.rs == srv {
			a.rs = nil
		}
		if a.active == "relay-server" {
			a.active = ""
			a.busy = false
		}
		a.rsCancel = nil
		a.mu.Unlock()
		cancel()
	}()
	return nil
}
