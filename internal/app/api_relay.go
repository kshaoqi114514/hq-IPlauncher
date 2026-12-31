package app

import (
	"context"
	"errors"
	"hqip/internal/config"
	"hqip/internal/proto"
	"hqip/internal/relay"
	"net"
	"net/http"
	"strconv"
	"strings"
)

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
	a.clientSt = relay.ClientStatus{
		Phase:   "connecting",
		Message: "正在连接服务端…",
		Server:  net.JoinHostPort(server, strconv.Itoa(port)),
	}
	fp := a.cfg.RelayServerFP
	dir := a.dir
	a.mu.Unlock()
	a.saveConfigBestEffort("启动中转客户端")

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
	listenHost := a.cfg.Server.ListenHost
	if listenHost == "" {
		listenHost = "0.0.0.0"
	}
	limits := relay.LimitsFromConfig(a.cfg.Server.ServerLimits)
	a.mu.Unlock()
	a.saveConfigBestEffort("启动中转服务端")

	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost:  listenHost,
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
		Limits:      limits,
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
		// finish 统一收尾：两处退出路径（启动失败/正常运行结束）都走同一套状态复位。
		finish := func() {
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
		}
		select {
		case err := <-errCh:
			finish()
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
		finish()
		cancel()
	}()
	return nil
}
