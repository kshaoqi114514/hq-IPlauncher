package p2p

import (
	"context"
	"crypto/subtle"
	"errors"
	"hqip/internal/aeadchan"
	"hqip/internal/frag"
	"hqip/internal/link"
	"hqip/internal/mux"
	"hqip/internal/proto"
	"hqip/internal/rudp"
	"hqip/internal/tlsutil"
	"net"
	"strconv"
	"time"
)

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
	est, ok, err := a.waitUDPReply(ctx, uc, buf, targets, pkt, nonce[:], kp, udpPunchPhase{
		until:       deadline,
		sendEvery:   300 * time.Millisecond,
		readWait:    120 * time.Millisecond,
		errLabel:    "UDP 打洞握手失败",
		trackRounds: true,
	})
	if err != nil {
		return nil, "", err
	}
	if ok {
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
	est, ok, err = a.waitUDPReply(ctx, uc, buf, targets, pkt, nonce[:], kp, udpPunchPhase{
		until:     waitUntil,
		sendEvery: receiptPunchInterval,
		readWait:  200 * time.Millisecond,
		errLabel:  "回执打洞握手失败",
	})
	if err != nil {
		return nil, "", err
	}
	if ok {
		taken = true
		return est, "UDP 回执打洞", nil
	}
	return nil, "", ErrReceiptTimeout
}

// udpPunchPhase 描述一次 UDP 打洞等待窗口的参数。
type udpPunchPhase struct {
	until       time.Time     // 窗口截止时间
	sendEvery   time.Duration // 向候选地址重发打洞报文的间隔
	readWait    time.Duration // 单次读包超时
	errLabel    string        // 握手失败时的日志前缀
	trackRounds bool          // 是否把重发轮次写入状态（仅直连阶段展示）
}

// waitUDPReply 是直连与回执两个打洞阶段共用的等待循环：
// 周期重发打洞报文、读取并校验共享端应答、完成 UDP 握手。
// 返回 (est, true, nil) 表示成功；(nil, false, nil) 表示窗口结束仍未成功，
// 由调用方决定转入回执阶段或报告超时；error 为应终止流程的致命错误。
func (a *AccessSession) waitUDPReply(ctx context.Context, uc *net.UDPConn, buf []byte, targets []*net.UDPAddr, pkt, nonce []byte, kp *aeadchan.KeyPair, ph udpPunchPhase) (*established, bool, error) {
	nextSend := time.Now()
	rounds := 0
	for time.Now().Before(ph.until) {
		if !a.running() || ctx.Err() != nil {
			return nil, false, ErrStopped
		}
		if !time.Now().Before(nextSend) {
			rounds++
			for _, t := range targets {
				_, _ = uc.WriteToUDP(pkt, t)
			}
			if ph.trackRounds {
				a.setRounds(rounds)
			}
			nextSend = time.Now().Add(ph.sendEvery)
		}
		_ = uc.SetReadDeadline(time.Now().Add(ph.readWait))
		n, from, err := uc.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		rm, ok := a.parseReply(buf[:n])
		if !ok {
			if a.replyFPMismatch(buf[:n]) {
				a.logf("UDP 应答的证书指纹与连接码不一致：连接码可能被篡改")
				return nil, false, ErrFingerprintMismatch
			}
			continue
		}
		est, err := a.handshakeUDP(uc, from, rm, nonce, kp, pkt)
		if err != nil {
			a.logError("%s：%v", ph.errLabel, err)
			return nil, false, err
		}
		return est, true, nil
	}
	return nil, false, nil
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
