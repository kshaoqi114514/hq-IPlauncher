package p2p

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hqip/internal/aeadchan"
	"hqip/internal/frag"
	"hqip/internal/link"
	"hqip/internal/mux"
	"hqip/internal/nat"
	"hqip/internal/proto"
	"hqip/internal/rudp"
	"hqip/internal/tlsutil"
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

func (a *AccessSession) tryTCP(ctx context.Context) (*established, string, error) {
	list := orderCandidates(a.code.Cand, "tcp", map[string]int{"ipv6": 0, "lan": 1, "upnp": 2, "wan": 3, "pred": 4})
	if len(list) == 0 {
		return nil, "", errors.New("连接码中没有 TCP 候选地址")
	}
	for _, c := range list {
		if !a.running() || ctx.Err() != nil {
			return nil, "", ErrStopped
		}
		a.setStatus(func(st *Status) { st.Message = "尝试 TCP 直连 " + c.Addr })
		// 局域网候选给稍长的拨号超时：Windows 对本机网卡地址上已关闭端口的拒绝
		// 要 ~2s 才返回（RST），1.5s 超时会被误判成普通超时；同时这也让“对端
		// 端口已关闭”的判断能落在同一轮拨号内。
		dialTimeout := 1500 * time.Millisecond
		if c.Kind == "lan" {
			dialTimeout = 2500 * time.Millisecond
		}
		d := net.Dialer{Timeout: dialTimeout}
		conn, err := d.DialContext(ctx, "tcp", c.Addr)
		if err != nil {
			a.logf("TCP 候选 %s 不可达：%v", c.Addr, err)
			// 直达候选明确返回 RST：对端主机在线但监听端口已关闭，说明共享端已停止
			// 或该连接码已被其他设备使用，再走 UDP 打洞 / 等回执没有意义。
			if isConnRefused(err) && directCandidate(c.Kind) {
				a.logf("TCP 直连被拒绝：对端端口已关闭（共享端已停止或连接码已被使用）")
				return nil, "", ErrCodeUsed
			}
			continue
		}
		est, err := a.handshakeTCP(conn)
		if err != nil {
			_ = conn.Close()
			a.logf("TCP 候选 %s 握手失败：%v", c.Addr, err)
			// 证书指纹与连接码不一致：连接码被篡改或已不是对方的码，继续试别的
			// 候选或等回执都没有意义，直接失败并给出明确提示。
			if errors.Is(err, ErrFingerprintMismatch) {
				a.logf("共享端证书指纹与连接码不一致：连接码可能被篡改，停止尝试")
				return nil, "", ErrFingerprintMismatch
			}
			if isConnRefused(err) && directCandidate(c.Kind) {
				return nil, "", ErrCodeUsed
			}
			continue
		}
		return est, pathForKind(c.Kind, "tcp"), nil
	}
	return nil, "", errors.New("TCP 直连未成功")
}

func (a *AccessSession) handshakeTCP(conn net.Conn) (*established, error) {
	kp, err := aeadchan.NewKeyPair()
	if err != nil {
		return nil, err
	}
	var nonce [8]byte
	if _, err := randRead(nonce[:]); err != nil {
		return nil, err
	}
	m := &punchMsg{role: roleAccess, id: a.codeID, nonce: nonce, pub: kp.Pub, fp: a.id.Fingerprint}
	pkt, err := encodePunch(m, a.mac)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	if _, err := conn.Write(pkt); err != nil {
		return nil, err
	}
	reply := make([]byte, punchLen)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return nil, errors.New("未收到共享端应答")
	}
	rm, err := decodePunch(reply, a.mac, roleShare)
	if err != nil {
		return nil, err
	}
	if rm.id != a.codeID {
		return nil, errors.New("应答会话 ID 不匹配")
	}
	if subtle.ConstantTimeCompare(rm.fp[:], a.pin[:]) != 1 {
		return nil, ErrFingerprintMismatch
	}
	_ = conn.SetDeadline(time.Time{})
	tc, err := tlsClient(conn, a.id, a.pin)
	if err != nil {
		// TLS 指纹固定校验（tlsutil.checkPin）发现证书指纹不匹配时同样属于篡改/过期码。
		if strings.Contains(err.Error(), "指纹") {
			return nil, ErrFingerprintMismatch
		}
		return nil, err
	}
	if err := verifyPeerFP(tc, rm.fp); err != nil {
		_ = tc.Close()
		return nil, ErrFingerprintMismatch
	}
	mc := mux.NewClient(tc)
	return &established{
		tc:       tc,
		mc:       mc,
		dg:       frag.New(muxDatagram{m: mc}, aeadchan.MaxPlaintext),
		path:     "TCP 直连",
		peerAddr: conn.RemoteAddr().String(),
		sas:      tlsutil.SAS(a.psk, rm.fp, a.id.Fingerprint),
	}, nil
}

// udpTargets 生成 UDP 打洞目标，含对称 NAT 端口预测。
func (a *AccessSession) udpTargets() []*net.UDPAddr {
	list := orderCandidates(a.code.Cand, "udp", map[string]int{"ipv6": 0, "lan": 1, "upnp": 2, "wan": 3})
	var out []*net.UDPAddr
	seen := map[string]bool{}
	add := func(addr string) {
		if seen[addr] || len(out) >= 64 {
			return
		}
		ra, err := net.ResolveUDPAddr("udp4", addr)
		if err != nil {
			return
		}
		seen[addr] = true
		out = append(out, ra)
	}
	for _, c := range list {
		add(c.Addr)
	}
	// 对称 NAT：按固定步长预测端口。
	if a.code.NAT == "NAT4" {
		for _, c := range list {
			host, portStr, err := net.SplitHostPort(c.Addr)
			if err != nil || c.Kind != "wan" {
				continue
			}
			port, err := strconv.Atoi(portStr)
			if err != nil {
				continue
			}
			for _, p := range predictPorts(port, 1, 8) {
				add(net.JoinHostPort(host, strconv.Itoa(p)))
			}
		}
	}
	return out
}

// parseReply 校验收到的共享端打洞报文：角色、会话 ID、证书指纹都必须匹配连接码。
func (a *AccessSession) parseReply(pkt []byte) (*punchMsg, bool) {
	if len(pkt) != punchLen {
		return nil, false
	}
	rm, err := decodePunch(pkt, a.mac, roleShare)
	if err != nil || rm.id != a.codeID {
		return nil, false
	}
	if subtle.ConstantTimeCompare(rm.fp[:], a.pin[:]) != 1 {
		return nil, false
	}
	return rm, true
}

// replyFPMismatch 判断一个未通过 parseReply 的报文是否其实是共享端发来的合法打洞应答，
// 只是其证书指纹与连接码里固定的不一致（连接码被篡改或已重新生成过）。
func (a *AccessSession) replyFPMismatch(pkt []byte) bool {
	if len(pkt) != punchLen {
		return false
	}
	rm, err := decodePunch(pkt, a.mac, roleShare)
	if err != nil || rm.id != a.codeID {
		return false
	}
	return subtle.ConstantTimeCompare(rm.fp[:], a.pin[:]) != 1
}

// tryUDP 先直接向共享端候选地址打洞；超时后转入回执打洞阶段。
//
// 双方都在端口受限 NAT（NAT3）后时，共享端 NAT 会丢弃访问端发来的首包，
// 直接打洞不可能成功；此时把携带本机公网映射地址的回执码（HQ2-）交回共享端，
// 由共享端先向访问端出站打开它自己的 NAT 过滤，访问端保持同一套接字与映射，
// 收到共享端打洞报文后即可建立隧道。
func (a *AccessSession) tryUDP(ctx context.Context) (*established, string, error) {
	targets := a.udpTargets()
	if len(targets) == 0 {
		return nil, "", errors.New("连接码中没有 UDP 候选地址")
	}
	a.logf("开始 UDP 打洞：%d 个目标地址", len(targets))
	uc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, "", errors.New("无法创建 UDP 打洞套接字")
	}
	taken := false
	defer func() {
		if !taken {
			_ = uc.Close()
		}
	}()

	kp, err := aeadchan.NewKeyPair()
	if err != nil {
		return nil, "", err
	}
	var nonce [8]byte
	if _, err := randRead(nonce[:]); err != nil {
		return nil, "", err
	}
	m := &punchMsg{role: roleAccess, id: a.codeID, nonce: nonce, pub: kp.Pub, fp: a.id.Fingerprint}
	pkt, err := encodePunch(m, a.mac)
	if err != nil {
		return nil, "", err
	}

	buf := make([]byte, 2048)

	// 阶段一：直接打洞。对端为全锥 NAT、公网直连或已建立 UPnP 映射时在此成功。
	deadline := time.Now().Add(udpDirectWindow)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	nextSend := time.Now()
	rounds := 0
	for time.Now().Before(deadline) {
		if !a.running() || ctx.Err() != nil {
			return nil, "", ErrStopped
		}
		if !time.Now().Before(nextSend) {
			rounds++
			for _, t := range targets {
				_, _ = uc.WriteToUDP(pkt, t)
			}
			a.setRounds(rounds)
			nextSend = time.Now().Add(300 * time.Millisecond)
		}
		_ = uc.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
		n, from, err := uc.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		rm, ok := a.parseReply(buf[:n])
		if !ok {
			if a.replyFPMismatch(buf[:n]) {
				a.logf("UDP 应答的证书指纹与连接码不一致：连接码可能被篡改")
				return nil, "", ErrFingerprintMismatch
			}
			continue
		}
		est, err := a.handshakeUDP(uc, from, rm, nonce[:], kp, pkt)
		if err != nil {
			a.logError("UDP 打洞握手失败：%v", err)
			return nil, "", err
		}
		taken = true
		return est, "UDP 打洞", nil
	}
	if !a.running() || ctx.Err() != nil {
		return nil, "", ErrStopped
	}
	// 对称 NAT（NAT4）下按回执打洞成功率极低，保持原有的快速失败提示。
	if a.code.NAT == "NAT4" || a.Status().NATKind == "NAT4" {
		return nil, "", errors.New("UDP 打洞超时")
	}

	// 阶段二：回执打洞。生成回执码并等待共享端按回执主动打洞。
	receipt, rerr := a.buildReceipt(uc)
	if rerr != nil {
		a.logf("生成回执码失败：%v", rerr)
		return nil, "", errors.New("UDP 打洞超时")
	}
	a.setStatus(func(st *Status) {
		st.Phase = PhaseAwaitReceipt
		st.Receipt = receipt
		st.Message = "直连未成功：请把回执码发回给共享端，由共享端粘贴后继续打洞"
	})
	a.logf("直连未成功，已生成回执码（HQ2-），等待共享端按回执码发起打洞")

	waitUntil := time.Unix(a.code.EXP, 0)
	if lim := time.Now().Add(proto.ReceiptTTL); waitUntil.After(lim) {
		waitUntil = lim
	}
	nextSend = time.Now()
	for time.Now().Before(waitUntil) {
		if !a.running() || ctx.Err() != nil {
			return nil, "", ErrStopped
		}
		if !time.Now().Before(nextSend) {
			// 持续向共享端候选地址发包：保持本机 NAT 映射，并确保本机 NAT 放行共享端地址。
			for _, t := range targets {
				_, _ = uc.WriteToUDP(pkt, t)
			}
			nextSend = time.Now().Add(receiptPunchInterval)
		}
		_ = uc.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, from, err := uc.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		rm, ok := a.parseReply(buf[:n])
		if !ok {
			if a.replyFPMismatch(buf[:n]) {
				a.logf("UDP 应答的证书指纹与连接码不一致：连接码可能被篡改")
				return nil, "", ErrFingerprintMismatch
			}
			continue
		}
		est, err := a.handshakeUDP(uc, from, rm, nonce[:], kp, pkt)
		if err != nil {
			a.logError("回执打洞握手失败：%v", err)
			return nil, "", err
		}
		taken = true
		return est, "UDP 回执打洞", nil
	}
	return nil, "", ErrReceiptTimeout
}

// buildReceipt 在打洞套接字上探测本机公网映射，生成回执码（HQ2-）。
func (a *AccessSession) buildReceipt(uc *net.UDPConn) (string, error) {
	servers := a.cfg.STUN
	if len(servers) == 0 {
		servers = defaultSTUN()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	mapped := stunMapped(ctx, uc, servers)
	cancel()
	if !mapped.IsValid() {
		return "", errors.New("STUN 未返回本机映射地址")
	}
	cands := []proto.Candidate{{Net: "udp", Kind: "wan", Addr: mapped.String()}}
	port := uc.LocalAddr().(*net.UDPAddr).Port
	lan, _ := localIPs()
	for _, ip := range lan {
		addr, err := proto.JoinHostPort(ip, port)
		if err != nil {
			continue
		}
		cands = append(cands, proto.Candidate{Net: "udp", Kind: "lan", Addr: addr})
	}
	now := time.Now()
	exp := a.code.EXP
	if lim := now.Add(proto.ReceiptTTL).Unix(); exp > lim {
		exp = lim
	}
	if exp <= now.Unix() {
		return "", errors.New("连接码已过期")
	}
	natKind := a.Status().NATKind
	if natKind == "" {
		natKind = "unknown"
	}
	r := &proto.Receipt{
		V:    proto.ReceiptVersion,
		ID:   a.code.ID,
		NAT:  natKind,
		Cand: cands,
		FP:   a.id.FPHex(),
		IAT:  now.Unix(),
		EXP:  exp,
	}
	return r.Encode(a.psk)
}

// handshakeUDP 在打洞套接字上建立 RUDP + TLS + 加密数据报通道。
// selfPkt 是本端打洞报文：接管套接字前补发几次，确保共享端已记录本端公钥与 nonce
// （共享端按回执主动打洞时，可能先收到可靠层首包，之后才收到打洞报文）。
func (a *AccessSession) handshakeUDP(uc *net.UDPConn, from *net.UDPAddr, rm *punchMsg, nonce []byte, kp *aeadchan.KeyPair, selfPkt []byte) (*established, error) {
	secret, err := kp.Shared(rm.pub)
	if err != nil {
		return nil, err
	}
	sendKey, recvKey, err := sessionKeys(secret, a.codeID[:], nonce, rm.nonce[:], false)
	if err != nil {
		return nil, err
	}
	for i := 0; i < 3; i++ {
		_, _ = uc.WriteToUDP(selfPkt, from)
		if i < 2 {
			time.Sleep(30 * time.Millisecond)
		}
	}
	lm := link.New(uc, from)
	sess := rudp.NewSession(lm.Endpoint(link.MagicRudp), rudp.RoleClient)
	hctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := sess.Run(hctx); err != nil {
		_ = lm.Close()
		return nil, errors.New("UDP 可靠层握手失败")
	}
	tc, err := tlsClient(rudp.NewConn(sess), a.id, a.pin)
	if err != nil {
		_ = lm.Close()
		return nil, err
	}
	if err := verifyPeerFP(tc, rm.fp); err != nil {
		_ = tc.Close()
		_ = lm.Close()
		return nil, err
	}
	ch, err := aeadchan.NewChannel(lm.Endpoint(link.MagicDgram), sendKey, recvKey)
	if err != nil {
		_ = tc.Close()
		_ = lm.Close()
		return nil, err
	}
	mc := mux.NewClient(tc)
	return &established{
		tc:       tc,
		mc:       mc,
		dg:       frag.New(linkDatagram{ch: ch}, aeadchan.MaxPlaintext),
		path:     "UDP 打洞",
		peerAddr: from.String(),
		sas:      tlsutil.SAS(a.psk, rm.fp, a.id.Fingerprint),
	}, nil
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
		go serveLocalTCP(a.tcpLn, est.mc)
	}
	if a.udpLn != nil {
		newVisitorUDP(a.udpLn, est.dg)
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
