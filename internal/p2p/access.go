package p2p

import (
	"context"
	"errors"
	"fmt"
	"hqip/internal/nat"
	"hqip/internal/proto"
	"hqip/internal/tlsutil"
	"net"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	// udpDirectWindow 是访问端直接向共享端候选地址 UDP 打洞的时长，
	// 超时后转入回执打洞阶段。声明为变量便于测试缩短。
	udpDirectWindow = 8 * time.Second
	// receiptPunchInterval 是等待回执阶段访问端向共享端候选地址保活发送的间隔，
	// 用于维持本机 NAT 映射与过滤条目。
	receiptPunchInterval = 800 * time.Millisecond
	// sharePunchInterval 是共享端按回执码向访问端候选地址主动打洞的发送间隔。
	sharePunchInterval = 200 * time.Millisecond
)

// ConnectAccess 解析连接码、绑定本机监听端口，并异步开始打洞。
func ConnectAccess(ctx context.Context, cfg AccessConfig) (*AccessSession, error) {
	code, err := proto.DecodeCode(cfg.Code)
	if err != nil {
		return nil, err
	}
	if err := code.CheckFresh(time.Now()); err != nil {
		return nil, err
	}
	protoName, err := proto.NormalizeProto(code.Proto)
	if err != nil {
		return nil, err
	}
	if !proto.ValidPort(cfg.ListenPort) {
		return nil, errors.New("本机监听端口必须在 1-65535 之间")
	}
	host := cfg.ListenHost
	if host == "" {
		host = "127.0.0.1"
	}
	if !proto.ValidHost(host) {
		return nil, errors.New("本机监听地址不合法")
	}
	psk, err := code.PinnedPSK()
	if err != nil {
		return nil, err
	}
	fp, err := code.PinnedFingerprint()
	if err != nil {
		return nil, err
	}
	var pin [32]byte
	copy(pin[:], fp)
	id, err := tlsutil.NewIdentity("hq-IPlauncher")
	if err != nil {
		return nil, errors.New("生成会话证书失败")
	}
	codeID, err := decodeCodeID(code.ID)
	if err != nil {
		return nil, err
	}

	listenAddr := net.JoinHostPort(host, strconv.Itoa(cfg.ListenPort))
	var tcpLn net.Listener
	var udpLn *net.UDPConn
	if protoName != "udp" {
		tcpLn, err = net.Listen("tcp", listenAddr)
		if err != nil {
			return nil, errors.New("无法监听本机端口 " + strconv.Itoa(cfg.ListenPort) + "：" + err.Error())
		}
	}
	if protoName != "tcp" {
		ua, rerr := net.ResolveUDPAddr("udp", listenAddr)
		if rerr != nil {
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			return nil, errors.New("本机监听地址不合法")
		}
		udpLn, err = net.ListenUDP("udp", ua)
		if err != nil {
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			return nil, errors.New("无法监听本机 UDP 端口 " + strconv.Itoa(cfg.ListenPort) + "：" + err.Error())
		}
	}

	a := &AccessSession{
		cfg:    cfg,
		id:     id,
		code:   code,
		codeID: codeID,
		psk:    psk,
		mac:    macKey(psk),
		pin:    pin,
		tcpLn:  tcpLn,
		udpLn:  udpLn,
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	a.status = Status{
		Phase:      PhaseConnecting,
		NATKind:    string(nat.Unknown),
		NATLabel:   "探测中",
		PeerNAT:    nat.ParseKind(code.NAT).Label(),
		Candidates: statusCandidates(code.Cand),
		Message:    "正在尝试直连…",
		ExpiresAt:  code.EXP,
		Peers:      []PeerInfo{},
		PeerCount:  0,
	}
	go a.run(ctx, protoName, host, cfg.ListenPort)
	return a, nil
}

// Close 停止访问端并释放资源；非失败场景下把状态收敛为 stopped（手动停止不再显示成错误）。
func (a *AccessSession) Close() {
	a.stopOnce.Do(func() {
		close(a.stop)
		if a.tcpLn != nil {
			_ = a.tcpLn.Close()
		}
		if a.udpLn != nil {
			_ = a.udpLn.Close()
		}
		a.mu.Lock()
		if a.mc != nil {
			_ = a.mc.Close()
		}
		a.mu.Unlock()
	})
	a.markStopped()
}

// markStopped 把会话收敛为已停止（保留已写入的 error 原因，不覆盖真实失败）。
func (a *AccessSession) markStopped() {
	a.setStatus(func(st *Status) {
		if st.Phase == PhaseError {
			return
		}
		st.Phase = PhaseStopped
		st.Message = "已停止"
		st.Error = ""
		st.Receipt = ""
	})
}

func (a *AccessSession) running() bool {
	select {
	case <-a.stop:
		return false
	default:
		return true
	}
}

func (a *AccessSession) fail(err error) {
	reason := a.failureReason(err)
	a.setStatus(func(st *Status) {
		st.Phase = PhaseError
		st.Error = reason
		st.Message = "连接失败"
	})
	a.logError("P2P 访问端失败：%s（底层错误：%v）", reason, err)
	a.Close()
}

func (a *AccessSession) failureReason(err error) string {
	st := a.Status()
	hasUPnP := false
	hasIPv6 := false
	for _, c := range a.code.Cand {
		if c.Kind == "upnp" {
			hasUPnP = true
		}
		if c.Kind == "ipv6" {
			hasIPv6 = true
		}
	}
	switch {
	case errors.Is(err, ErrCodeUsed):
		return "连接码已失效：共享端已停止，或该连接码已被其他设备使用（对端端口已关闭）；请让对方重新生成连接码"
	case errors.Is(err, ErrFingerprintMismatch):
		return "连接码证书指纹与共享端不一致：连接码可能被篡改，或对方已重新生成过连接码；请向对方重新索取连接码"
	case a.code.NAT == "NAT4":
		return "对端为对称 NAT（NAT4），无法直连；请让对端改用公网 IP 中转模式"
	case st.NATKind == "NAT4":
		return "本机为对称 NAT（NAT4），打洞成功率极低；建议改用公网 IP 中转模式"
	case errors.Is(err, ErrStopped):
		return "已手动断开"
	case errors.Is(err, ErrReceiptTimeout):
		return fmt.Sprintf("回执打洞超时（本机 %s / 对端 %s）：未等到共享端按回执码发起的打洞；请确认对方已在共享端粘贴回执码，或改用公网 IP 中转模式",
			st.NATLabel, st.PeerNAT)
	default:
		msg := fmt.Sprintf("打洞失败（本机 %s / 对端 %s）：可能 UDP 被封锁、处于运营商大内网（CGNAT）或防火墙拦截；请重试，或改用公网 IP 中转模式",
			st.NATLabel, st.PeerNAT)
		// 附带底层失败原因（例如 TCP 各候选的最后错误），避免界面只有笼统提示无从排查。
		if err != nil {
			if detail := strings.TrimSpace(err.Error()); detail != "" {
				msg += "；最近错误：" + detail
			}
		}
		if !hasUPnP && !hasIPv6 {
			msg += "。对端未建立 UPnP 映射且无公网 IPv6，请在路由器开启 UPnP，或改用中转模式"
		}
		return msg
	}
}

func (a *AccessSession) run(ctx context.Context, protoName, host string, port int) {
	defer close(a.done)
	defer func() {
		if r := recover(); r != nil {
			a.fail(errors.New("访问端发生内部错误"))
		}
	}()
	go func() {
		servers := a.cfg.STUN
		if len(servers) == 0 {
			servers = defaultSTUN()
		}
		rep := nat.Detect(ctx, servers, 1200*time.Millisecond)
		a.logf("本机 NAT 检测：%s", rep.Describe())
		a.setStatus(func(st *Status) {
			st.NATKind = string(rep.Kind)
			st.NATLabel = rep.Kind.Label()
		})
	}()

	est, path, err := a.tryTCP(ctx)
	if err != nil && ctx.Err() == nil && a.running() && !errors.Is(err, ErrCodeUsed) && !errors.Is(err, ErrFingerprintMismatch) {
		est, path, err = a.tryUDP(ctx)
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// 用户主动断开（或上层取消上下文）是正常收敛，不应落成红色 error 状态。
		if errors.Is(err, ErrStopped) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			a.markStopped()
			return
		}
		a.fail(err)
		return
	}
	a.activate(est, path, protoName, host, port)
}

func (a *AccessSession) setRounds(n int) {
	a.setStatus(func(st *Status) { st.Rounds = n })
}

type candOrder struct {
	c     proto.Candidate
	order int
}

func orderCandidates(list []proto.Candidate, network string, kinds map[string]int) []proto.Candidate {
	var tmp []candOrder
	for _, c := range list {
		if c.Net != network {
			continue
		}
		o, ok := kinds[c.Kind]
		if !ok {
			continue
		}
		tmp = append(tmp, candOrder{c: c, order: o})
	}
	sort.SliceStable(tmp, func(i, j int) bool { return tmp[i].order < tmp[j].order })
	out := make([]proto.Candidate, 0, len(tmp))
	for _, t := range tmp {
		out = append(out, t.c)
	}
	return out
}

// directCandidate 表示该候选地址直达共享端主机本身，不经过可能伪造 RST 的中间设备。
// 只有直达候选的“连接被拒绝”才能证明对端端口已关闭。
func directCandidate(kind string) bool {
	switch kind {
	case "lan", "ipv6", "upnp":
		return true
	}
	return false
}

// isConnRefused 判断错误是否为对端明确的“连接被拒绝”（TCP RST）。
func isConnRefused(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "actively refused") || strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "积极拒绝")
}

func pathForKind(kind, network string) string {
	switch kind {
	case "ipv6":
		return "IPv6 直连"
	case "lan":
		return "局域网直连"
	case "upnp":
		return "UPnP 端口映射"
	case "wan":
		if network == "udp" {
			return "UDP 打洞"
		}
		return "TCP 打洞"
	case "pred":
		return "端口预测打洞"
	default:
		return "直连"
	}
}

func (a *AccessSession) activate(est *established, path, protoName, host string, port int) {
	a.mu.Lock()
	a.mc = est.mc
	a.mu.Unlock()
	if a.tcpLn != nil {
		go serveLocalTCP(a.tcpLn, est.mc, a.logf)
	}
	if a.udpLn != nil {
		newVisitorUDP(a.udpLn, est.dg, a.logf)
	}
	peerNAT := nat.ParseKind(a.code.NAT).Label()
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	a.setStatus(func(st *Status) {
		st.Phase = PhaseConnected
		st.Path = path
		st.SAS = est.sas
		st.PeerAddr = est.peerAddr
		st.PeerNAT = peerNAT
		st.CodeUsed = true
		st.Receipt = ""
		if protoName == "udp" {
			st.Message = "已就绪：把 UDP 客户端指向 " + addr
		} else {
			st.Message = "已就绪：把客户端指向 " + addr
		}
	})
	a.logf("P2P 访问端已连接：路径=%s 对端=%s 校验码=%s", path, est.peerAddr, est.sas)

	select {
	case <-est.mc.Done():
	case <-a.stop:
	}
	_ = est.tc.Close()
	// 隧道结束后释放本机监听端口：会话随后会被 app 层置空，若不在这里关闭，
	// 用户再用同一端口重连会报“无法监听本机端口 … bind 占用”。
	if a.tcpLn != nil {
		_ = a.tcpLn.Close()
	}
	if a.udpLn != nil {
		_ = a.udpLn.Close()
	}
	a.setStatus(func(st *Status) {
		if st.Phase == PhaseConnected {
			st.Phase = PhaseStopped
			st.Message = "连接已断开"
		}
	})
}
