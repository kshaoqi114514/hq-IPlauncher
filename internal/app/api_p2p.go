package app

import (
	"context"
	"errors"
	"fmt"
	"hqip/internal/p2p"
	"hqip/internal/proto"
	"net/http"
	"strings"
)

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

// startShare 启动 P2P 共享端：同步等待 NAT 探测/监听就绪后返回，失败原因直接返回给调用方。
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
	host, err := a.resolveShareTargetLocked(tunnelID)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	// 只记录本次分享使用的端口与主机，不回写隧道预设：
	// 共享端临时改端口不应静默覆盖用户保存的隧道配置。
	a.cfg.SharePort = port
	a.cfg.ShareHost = host
	a.cfg.P2PRole = "share"
	a.active = "p2p-share"
	a.busy = true
	a.p2p = p2p.Status{Phase: p2p.PhasePreparing, Message: "正在探测 NAT 并收集候选地址…", NATLabel: "探测中", Peers: []p2p.PeerInfo{}}
	stun := append([]string(nil), a.cfg.STUN...)
	ctx, cancel := context.WithCancel(context.Background())
	a.p2pCancel = cancel
	a.mu.Unlock()
	a.saveConfigBestEffort("启动 P2P 共享")

	type startResult struct {
		sess *p2p.ShareSession
		err  error
	}
	resCh := make(chan startResult, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				resCh <- startResult{err: fmt.Errorf("共享端内部错误：%v", r)}
			}
		}()
		sess, err := p2p.StartShare(ctx, p2p.ShareConfig{
			LocalHost: host,
			LocalPort: port,
			Proto:     p,
			STUN:      stun,
			Logger:    a.log,
			OnUpdate:  a.setP2P,
		})
		resCh <- startResult{sess: sess, err: err}
	}()

	resetStopped := func() {
		a.mu.Lock()
		if a.active == "p2p-share" {
			a.active = ""
			a.busy = false
			a.p2pCancel = nil
			a.p2p = p2p.Status{Phase: p2p.PhaseStopped, NATLabel: "未检测", Message: "已停止", Peers: []p2p.PeerInfo{}}
		}
		a.mu.Unlock()
	}

	var res startResult
	select {
	case res = <-resCh:
	case <-ctx.Done():
		resetStopped()
		cancel()
		return errors.New("已停止")
	}
	if res.err != nil {
		cancel()
		if ctx.Err() != nil {
			resetStopped()
			return errors.New("已停止")
		}
		a.fail("p2p-share", res.err)
		a.mu.Lock()
		a.p2p.Phase = p2p.PhaseError
		a.p2p.Message = "启动失败"
		a.p2p.Error = res.err.Error()
		a.mu.Unlock()
		return res.err
	}
	sess := res.sess
	a.mu.Lock()
	if a.closed || a.active != "p2p-share" || ctx.Err() != nil {
		a.mu.Unlock()
		sess.Stop()
		cancel()
		resetStopped()
		return errors.New("已停止")
	}
	a.share = sess
	a.busy = false
	a.p2p = sess.Status()
	a.mu.Unlock()

	go func() {
		defer a.guard("p2p-share")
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
	a.p2p = p2p.Status{Phase: p2p.PhaseConnecting, Message: "正在解析连接码…", Peers: []p2p.PeerInfo{}}
	stun := append([]string(nil), a.cfg.STUN...)
	ctx, cancel := context.WithCancel(context.Background())
	a.p2pCancel = cancel
	a.mu.Unlock()
	a.saveConfigBestEffort("启动 P2P 访问")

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

// resolveShareTargetLocked 解析共享端要绑定的本机地址：选择了隧道预设时取该隧道的 LocalHost；
// 未选预设（手动填写）时沿用上次分享的主机，缺省回环地址。调用方必须已持有 a.mu。
// 该函数只读取配置，不会修改隧道预设。
func (a *App) resolveShareTargetLocked(tunnelID string) (string, error) {
	if tunnelID != "" {
		idx := a.cfg.FindTunnel(tunnelID)
		if idx < 0 {
			return "", errors.New("请选择有效的隧道")
		}
		if h := strings.TrimSpace(a.cfg.Tunnels[idx].LocalHost); h != "" {
			return h, nil
		}
	}
	if proto.ValidHost(a.cfg.ShareHost) {
		return a.cfg.ShareHost, nil
	}
	return "127.0.0.1", nil
}
