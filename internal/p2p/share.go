package p2p

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"

	"hqip/internal/aeadchan"
	"hqip/internal/link"
	"hqip/internal/mux"
	"hqip/internal/proto"
	"hqip/internal/rudp"
	"hqip/internal/tlsutil"
)

type established struct {
	tc       *tls.Conn
	mc       *mux.Conn
	dg       datagramIO
	path     string
	peerAddr string
	sas      string
	udpOwned bool
}

// StartShare 准备共享端：探测 NAT、生成候选地址与一次性连接码，然后等待访问端。
func StartShare(ctx context.Context, cfg ShareConfig) (*ShareSession, error) {
	if cfg.LocalPort < 1 || cfg.LocalPort > 65535 {
		return nil, errors.New("本机端口必须在 1-65535 之间")
	}
	protoName, err := proto.NormalizeProto(cfg.Proto)
	if err != nil {
		return nil, err
	}
	servers := cfg.STUN
	if len(servers) == 0 {
		servers = defaultSTUN()
	}
	id, err := tlsutil.NewIdentity("hq-IPlauncher")
	if err != nil {
		return nil, errors.New("生成会话证书失败")
	}
	g, err := gather(ctx, servers)
	if err != nil {
		return nil, err
	}
	psk, err := proto.NewPSK()
	if err != nil {
		g.cleanup()
		return nil, errors.New("生成一次性密钥失败")
	}
	idStr, err := proto.NewID()
	if err != nil {
		g.cleanup()
		return nil, errors.New("生成会话 ID 失败")
	}
	codeID, err := decodeCodeID(idStr)
	if err != nil {
		g.cleanup()
		return nil, err
	}
	now := time.Now()
	code := &proto.Code{
		V:     proto.CodeVersion,
		ID:    idStr,
		Proto: protoName,
		Port:  cfg.LocalPort,
		NAT:   string(g.report.Kind),
		Cand:  g.candidates,
		PSK:   mustEncode(psk),
		FP:    id.FPHex(),
		Name:  "hq-IPlauncher 直连",
		IAT:   now.Unix(),
		EXP:   now.Add(proto.CodeTTL).Unix(),
	}
	codeStr, err := code.Encode()
	if err != nil {
		g.cleanup()
		return nil, err
	}
	kp, err := aeadchan.NewKeyPair()
	if err != nil {
		g.cleanup()
		return nil, err
	}
	var punchNonce [8]byte
	if _, err := randRead(punchNonce[:]); err != nil {
		g.cleanup()
		return nil, errors.New("生成打洞随机数失败")
	}
	mac := macKey(psk)
	punchPkt, err := encodePunch(&punchMsg{role: roleShare, id: codeID, nonce: punchNonce, pub: kp.Pub, fp: id.Fingerprint}, mac)
	if err != nil {
		g.cleanup()
		return nil, errors.New("生成打洞报文失败")
	}
	s := &ShareSession{
		cfg:        cfg,
		g:          g,
		id:         id,
		kp:         kp,
		code:       code,
		codeID:     codeID,
		psk:        psk,
		mac:        mac,
		punchPkt:   punchPkt,
		punchNonce: punchNonce,
		ln:         g.tcpLn,
		uc:         g.udpConn,
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
		settled:    make(chan struct{}),
	}
	publicAddr := ""
	if g.report.Public.IsValid() {
		publicAddr = g.report.Public.String()
	}
	hasUPnP := false
	for _, c := range g.candidates {
		if c.Kind == "upnp" {
			hasUPnP = true
			break
		}
	}
	s.status = Status{
		Phase:      PhaseWaiting,
		Code:       codeStr,
		NATKind:    string(g.report.Kind),
		NATLabel:   g.report.Kind.Label(),
		PublicAddr: publicAddr,
		UPnP:       hasUPnP,
		Candidates: statusCandidates(g.candidates),
		Message:    "连接码已生成，请发送给访问端（10 分钟内有效，仅可使用一次）",
		CodeUsed:   false,
		ExpiresAt:  code.EXP,
	}
	s.watchdog = time.AfterFunc(time.Until(time.Unix(code.EXP, 0)), func() {
		s.fail("连接码已过期，请重新生成")
	})
	s.logf("P2P 共享端已就绪：%s，候选 %d 个，连接码有效期 10 分钟", g.report.Describe(), len(g.candidates))
	go s.serve(protoName)
	return s, nil
}

func mustEncode(b []byte) string {
	s, _ := proto.EncodeSecret(b)
	return s
}

func (s *ShareSession) stopped() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

func (s *ShareSession) fail(reason string) {
	s.setStatus(func(st *Status) {
		st.Phase = PhaseError
		st.Error = reason
		st.Message = "共享已停止"
	})
	s.logError("P2P 共享端失败：%s", reason)
	s.Stop()
}

// Stop 停止共享端并释放资源。
func (s *ShareSession) Stop() {
	s.stopOnce.Do(func() {
		close(s.stop)
		if s.watchdog != nil {
			s.watchdog.Stop()
		}
		if s.ln != nil {
			_ = s.ln.Close()
		}
		if s.uc != nil {
			_ = s.uc.Close()
		}
		s.mu.Lock()
		if s.mc != nil {
			_ = s.mc.Close()
		}
		s.mu.Unlock()
	})
}

func (s *ShareSession) serve(protoName string) {
	defer close(s.done)
	defer func() {
		if r := recover(); r != nil {
			s.logError("P2P 共享端内部错误：%v", r)
			s.setStatus(func(st *Status) {
				if st.Phase != PhaseStopped {
					st.Phase = PhaseError
					st.Error = "共享端发生内部错误，请重新生成连接码"
				}
			})
			s.Stop()
		}
	}()
	result := make(chan *established, 2)
	go s.acceptTCP(result)
	go s.acceptUDP(result)
	select {
	case est := <-result:
		if est == nil {
			return
		}
		s.activate(est, protoName)
	case <-s.stop:
	}
	s.g.cleanup()
}

func (s *ShareSession) activate(est *established, protoName string) {
	s.watchdog.Stop()
	s.mu.Lock()
	s.mc = est.mc
	s.mu.Unlock()
	s.setStatus(func(st *Status) {
		st.Phase = PhaseConnected
		st.Path = est.path
		st.SAS = est.sas
		st.PeerAddr = est.peerAddr
		st.CodeUsed = true
		st.Message = "隧道已建立，请与对方核对校验码"
	})
	s.logf("P2P 隧道已建立：路径=%s 对端=%s 校验码=%s", est.path, est.peerAddr, est.sas)

	s.serveTunnel(est.mc, est.dg, protoName)
	_ = est.tc.Close()
	s.setStatus(func(st *Status) {
		if st.Phase == PhaseConnected {
			st.Phase = PhaseStopped
			st.Message = "对端已断开连接"
		}
	})
}

// ApplyReceipt 接受访问端回传的回执码（HQ2-），向访问端的候选地址主动打洞。
//
// 当双方都位于端口受限 NAT（NAT3）之后时，访问端发往共享端公网映射地址的首包
// 会被共享端 NAT 的过滤规则丢弃，单向连接码无法打通；共享端按回执先向访问端
// 出站后，NAT 才会放行访问端的入站包，随后访问端收到共享端打洞报文即可建立隧道。
func (s *ShareSession) ApplyReceipt(text string) error {
	r, err := proto.DecodeReceipt(text, s.psk)
	if err != nil {
		return err
	}
	if r.ID != s.code.ID {
		return errors.New("回执码与当前连接码不匹配")
	}
	if err := r.CheckFresh(time.Now()); err != nil {
		return err
	}
	fp, err := r.Fingerprint()
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(fp[:], s.id.Fingerprint[:]) == 1 {
		return errors.New("这是共享端自己的指纹，请粘贴访问端显示的回执码")
	}
	var targets []*net.UDPAddr
	seen := make(map[string]bool)
	for _, c := range r.Cand {
		if seen[c.Addr] {
			continue
		}
		ra, rerr := net.ResolveUDPAddr("udp4", c.Addr)
		if rerr != nil || ra == nil || ra.IP == nil {
			continue
		}
		seen[c.Addr] = true
		targets = append(targets, ra)
	}
	if len(targets) == 0 {
		return errors.New("回执码中没有可用的 UDP 地址")
	}

	s.mu.Lock()
	if s.status.Phase != PhaseWaiting {
		s.mu.Unlock()
		return errors.New("共享端当前不在等待连接状态")
	}
	if s.receiptApplied {
		s.mu.Unlock()
		return errors.New("已接受过回执码，正在打洞，请勿重复提交")
	}
	s.receiptApplied = true
	s.peerFP = fp
	s.mu.Unlock()

	s.logf("已接受访问端回执码：%d 个目标地址，开始反向打洞", len(targets))
	s.setStatus(func(st *Status) { st.Message = "已收到访问端回执码，正在双向打洞…" })
	go s.punchPeer(targets)
	return nil
}

// punchPeer 按回执向访问端候选地址周期发送共享端打洞报文，
// 直到隧道建立（settled）、会话停止或连接码过期（watchdog 触发 Stop）。
func (s *ShareSession) punchPeer(targets []*net.UDPAddr) {
	tick := time.NewTicker(sharePunchInterval)
	defer tick.Stop()
	for {
		for _, t := range targets {
			_, _ = s.uc.WriteToUDP(s.punchPkt, t)
		}
		select {
		case <-s.stop:
			return
		case <-s.settled:
			return
		case <-tick.C:
		}
	}
}

// rejectPeer 在已接受回执时校验访问端打洞报文的证书指纹必须与回执一致。
func (s *ShareSession) rejectPeer(m *punchMsg) bool {
	s.mu.Lock()
	applied, fp := s.receiptApplied, s.peerFP
	s.mu.Unlock()
	if !applied {
		return false
	}
	return subtle.ConstantTimeCompare(m.fp[:], fp[:]) != 1
}

// receiptUsed 返回本次会话是否使用了回执码打洞。
func (s *ShareSession) receiptUsed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.receiptApplied
}

func (s *ShareSession) acceptTCP(result chan<- *established) {
	sem := make(chan struct{}, 8)
	var attempts atomic.Int64
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		if attempts.Add(1) > 128 {
			_ = c.Close()
			continue
		}
		select {
		case sem <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		go func(c net.Conn) {
			defer func() { <-sem }()
			s.handleTCP(c, result)
		}(c)
	}
}

func (s *ShareSession) handleTCP(c net.Conn, result chan<- *established) {
	defer func() {
		if r := recover(); r != nil {
			_ = c.Close()
		}
	}()
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	buf := make([]byte, punchLen)
	if _, err := io.ReadFull(c, buf); err != nil {
		_ = c.Close()
		return
	}
	m, err := decodePunch(buf, s.mac, roleAccess)
	if err != nil || m.id != s.codeID {
		_ = c.Close()
		return
	}
	if _, err := c.Write(s.punchPkt); err != nil {
		_ = c.Close()
		return
	}
	peerAddr := c.RemoteAddr().String()
	tc, err := tlsServer(c, s.id, m.fp)
	if err != nil {
		_ = c.Close()
		s.logError("TCP 直连 TLS 握手失败：%v", err)
		return
	}
	if err := verifyPeerFP(tc, m.fp); err != nil {
		_ = tc.Close()
		return
	}
	mc := mux.NewServer(tc)
	path := "TCP 直连"
	if ip := remoteIP(c); ip != nil && ip.IsLoopback() {
		path = "本机回环直连"
	}
	sas := tlsutil.SAS(s.psk, s.id.Fingerprint, m.fp)
	s.settle(result, &established{
		tc:       tc,
		mc:       mc,
		dg:       muxDatagram{m: mc},
		path:     path,
		peerAddr: peerAddr,
		sas:      sas,
	})
}

func remoteIP(c net.Conn) net.IP {
	if addr, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		return addr.IP
	}
	return nil
}

// acceptUDP 在打洞套接字上等待访问端，认证成功后接管该套接字。
//
// 有两条进入可靠层握手的路径：
//   - 访问端先发来打洞报文（普通直连路径）：回复共享端打洞报文后等待 'R'/'D' 首包；
//   - 共享端按回执码主动打洞后，访问端可能先收到共享端的报文并直接进入可靠层：
//     此时要求该来源地址此前已通过打洞报文认证，否则忽略（可靠层会自动重传）。
func (s *ShareSession) acceptUDP(result chan<- *established) {
	buf := make([]byte, 2048)
	var punch *punchMsg
	punchFrom := ""
	for {
		_ = s.g.udpConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, from, err := s.g.udpConn.ReadFromUDP(buf)
		if err != nil {
			if s.stopped() {
				return
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n == 0 {
			continue
		}
		if buf[0] == link.MagicRudp || buf[0] == link.MagicDgram {
			if punch == nil || from.String() != punchFrom {
				continue
			}
			s.serveUDPPeer(from, punch, result)
			return
		}
		if n != punchLen {
			continue
		}
		m, err := decodePunch(buf[:n], s.mac, roleAccess)
		if err != nil || m.id != s.codeID {
			continue
		}
		if s.rejectPeer(m) {
			continue
		}
		punch, punchFrom = m, from.String()
		for i := 0; i < 3; i++ {
			_, _ = s.g.udpConn.WriteToUDP(s.punchPkt, from)
			time.Sleep(60 * time.Millisecond)
		}
		// 等待访问端切换到可靠层，期间继续回应重复的打洞包。
		_ = s.g.udpConn.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			n2, from2, err := s.g.udpConn.ReadFromUDP(buf)
			if err != nil {
				break
			}
			if from2.String() != from.String() || n2 == 0 {
				continue
			}
			if buf[0] == link.MagicRudp || buf[0] == link.MagicDgram {
				break
			}
			if n2 == punchLen {
				_, _ = s.g.udpConn.WriteToUDP(s.punchPkt, from)
			}
		}
		s.serveUDPPeer(from, punch, result)
		return
	}
}

// serveUDPPeer 在打洞套接字上与已认证的访问端建立 RUDP + TLS + 加密数据报通道。
// 失败时关闭套接字；无论成败调用方随后都会退出 acceptUDP。
func (s *ShareSession) serveUDPPeer(from *net.UDPAddr, m *punchMsg, result chan<- *established) {
	lm := link.New(s.g.udpConn, from)
	ep := lm.Endpoint(link.MagicRudp)
	sess := rudp.NewSession(ep, rudp.RoleServer)
	hctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := sess.Run(hctx)
	cancel()
	if err != nil {
		lm.Close()
		s.logError("UDP 打洞后可靠层握手失败：%v", err)
		return
	}
	tc, err := tlsServer(rudp.NewConn(sess), s.id, m.fp)
	if err != nil {
		lm.Close()
		s.logError("UDP 打洞后 TLS 握手失败：%v", err)
		return
	}
	if err := verifyPeerFP(tc, m.fp); err != nil {
		_ = tc.Close()
		lm.Close()
		return
	}
	secret, err := s.kp.Shared(m.pub)
	if err != nil {
		_ = tc.Close()
		lm.Close()
		return
	}
	// 使用会话固定的 punchNonce：访问端收到的可能是应答，也可能是共享端按回执
	// 主动发出的打洞报文，两者携带的 nonce 必须相同，数据报密钥才能对上。
	sendKey, recvKey, err := sessionKeys(secret, s.codeID[:], m.nonce[:], s.punchNonce[:], true)
	if err != nil {
		_ = tc.Close()
		lm.Close()
		return
	}
	ch, err := aeadchan.NewChannel(lm.Endpoint(link.MagicDgram), sendKey, recvKey)
	if err != nil {
		_ = tc.Close()
		lm.Close()
		return
	}
	path := "UDP 打洞"
	if s.receiptUsed() {
		path = "UDP 回执打洞"
	}
	sas := tlsutil.SAS(s.psk, s.id.Fingerprint, m.fp)
	s.settle(result, &established{
		tc:       tc,
		mc:       mux.NewServer(tc),
		dg:       linkDatagram{ch: ch},
		path:     path,
		peerAddr: from.String(),
		sas:      sas,
		udpOwned: true,
	})
}

// settle 把已通过认证的隧道提交给 serve()。只有第一份握手会被接受；
// 同码并发时落败的访问端（第二份及之后的握手）会被立即关闭连接，
// 避免访问端各自显示“已连接”、却只有胜出一方能通数据的假连接。
func (s *ShareSession) settle(result chan<- *established, est *established) {
	first := false
	s.settleOnce.Do(func() {
		first = true
		close(s.settled)
		select {
		case result <- est:
		default:
			_ = est.tc.Close()
			return
		}
		_ = s.ln.Close()
		if !est.udpOwned {
			_ = s.g.udpConn.Close()
		}
	})
	if !first {
		_ = est.tc.Close()
	}
}
