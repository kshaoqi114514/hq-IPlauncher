package p2p

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	"hqip/internal/aeadchan"
	"hqip/internal/frag"
	"hqip/internal/link"
	"hqip/internal/mux"
	"hqip/internal/proto"
	"hqip/internal/rudp"
	"hqip/internal/tlsutil"
)

// maxSharePeers 是同一连接码下允许同时接入的访问端上限。
const maxSharePeers = 8

type established struct {
	tc       *tls.Conn
	mc       *mux.Conn
	dg       datagramIO
	path     string
	peerAddr string
	sas      string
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
		cfg:         cfg,
		g:           g,
		id:          id,
		kp:          kp,
		code:        code,
		codeID:      codeID,
		psk:         psk,
		mac:         mac,
		punchPkt:    punchPkt,
		punchNonce:  punchNonce,
		router:      link.NewRouter(g.udpConn),
		peers:       make([]*sharePeer, 0, maxSharePeers),
		pendingFP:   make(map[string]bool),
		receipts:    make(map[string]bool),
		receiptDone: make(map[string]chan struct{}),
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
		ln:          g.tcpLn,
		uc:          g.udpConn,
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
		Message:    "连接码已生成，请发送给访问端（10 分钟内有效，可接入多台设备）",
		CodeUsed:   false,
		ExpiresAt:  code.EXP,
		Peers:      []PeerInfo{},
		PeerCount:  0,
	}
	s.watchdog = time.AfterFunc(time.Until(time.Unix(code.EXP, 0)), s.onCodeExpired)
	s.logf("P2P 共享端已就绪：%s，候选 %d 个，连接码有效期 10 分钟，最多接入 %d 台设备",
		g.report.Describe(), len(g.candidates), maxSharePeers)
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

// emit 把状态快照交给上层回调；调用前不得持有 s.mu。
func (s *ShareSession) emit(st Status) {
	if s.cfg.OnUpdate != nil {
		s.cfg.OnUpdate(st)
	}
}

// peersLocked 返回当前在线设备的只读快照，调用方必须持有 s.mu。
func (s *ShareSession) peersLocked() []PeerInfo {
	out := make([]PeerInfo, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, PeerInfo{SAS: p.sas, Path: p.path, PeerAddr: p.peerAddr, Since: p.since})
	}
	return out
}

// refreshLegacyLocked 把旧单设备字段更新为最新接入的那台（peers 非空）或清空，调用方必须持有 s.mu。
func (s *ShareSession) refreshLegacyLocked() {
	if n := len(s.peers); n > 0 {
		last := s.peers[n-1]
		s.status.SAS, s.status.Path, s.status.PeerAddr = last.sas, last.path, last.peerAddr
	} else {
		s.status.SAS, s.status.Path, s.status.PeerAddr = "", "", ""
	}
}

// fail 把会话置为失败并停止所有资源。已写入的 error 原因不会被子状态覆盖。
func (s *ShareSession) fail(reason string) {
	s.setStatus(func(st *Status) {
		st.Phase = PhaseError
		st.Error = reason
		st.Message = "共享已停止"
	})
	s.logError("P2P 共享端失败：%s", reason)
	s.Stop()
}

// Stop 停止共享端并释放全部资源；状态置为 stopped（已处于 error 时保留失败原因）。
func (s *ShareSession) Stop() {
	s.stopOnce.Do(func() {
		close(s.stop)
		if s.watchdog != nil {
			s.watchdog.Stop()
		}
		if s.ln != nil {
			_ = s.ln.Close()
		}
		s.mu.Lock()
		peers := append([]*sharePeer(nil), s.peers...)
		s.peers = nil
		doneChans := make([]chan struct{}, 0, len(s.receiptDone))
		for fp, ch := range s.receiptDone {
			doneChans = append(doneChans, ch)
			delete(s.receiptDone, fp)
		}
		s.mu.Unlock()
		for _, ch := range doneChans {
			close(ch)
		}
		for _, p := range peers {
			if p.mc != nil {
				_ = p.mc.Close()
			}
			if p.tc != nil {
				_ = p.tc.Close()
			}
			if p.lm != nil {
				_ = p.lm.Close()
			}
		}
		if s.router != nil {
			_ = s.router.Close()
		} else if s.uc != nil {
			_ = s.uc.Close()
		}
		s.setStatus(func(st *Status) {
			if st.Phase != PhaseError {
				st.Phase = PhaseStopped
				st.Message = "已停止"
				st.Error = ""
			}
			// 连接码/回执一旦停止即失效，清空避免界面继续展示可复制的旧码。
			st.Code = ""
			st.Receipt = ""
			st.Peers = []PeerInfo{}
			st.PeerCount = 0
			st.SAS, st.Path, st.PeerAddr = "", "", ""
		})
	})
}

// onCodeExpired 在连接码到期时执行：只停止接纳新设备，已建立的隧道不受影响；
// 若当前没有任何在线设备则直接以过期失败结束会话。
func (s *ShareSession) onCodeExpired() {
	s.mu.Lock()
	if s.expired || s.stopped() {
		s.mu.Unlock()
		return
	}
	s.expired = true
	empty := len(s.peers) == 0
	if empty {
		s.mu.Unlock()
		s.fail("连接码已过期，请重新生成")
		return
	}
	// 还在等回执的设备无法再接入，停止其反向打洞协程。
	for fp, ch := range s.receiptDone {
		close(ch)
		delete(s.receiptDone, fp)
	}
	s.status.Message = "连接码已过期，新设备无法接入，已连接设备不受影响"
	st := s.status
	s.mu.Unlock()
	if s.ln != nil {
		_ = s.ln.Close() // 关闭 TCP 监听拒绝新接入；UDP 新打洞由 expired 标志拦截
	}
	s.emit(st)
}

func (s *ShareSession) reservePeer(fpHex string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expired || s.stopped() {
		return false
	}
	if s.pendingFP[fpHex] {
		return false
	}
	for _, p := range s.peers {
		if p.fp == fpHex {
			return false
		}
	}
	if len(s.peers)+len(s.pendingFP) >= maxSharePeers {
		return false
	}
	s.pendingFP[fpHex] = true
	return true
}

func (s *ShareSession) releasePeer(fpHex string) {
	s.mu.Lock()
	delete(s.pendingFP, fpHex)
	s.mu.Unlock()
}

// addPeer 把已完成握手的访问端加入在线列表；失败时调用方负责关闭连接并释放预留名额。
func (s *ShareSession) addPeer(p *sharePeer) bool {
	s.mu.Lock()
	if s.stopped() || s.expired || !s.pendingFP[p.fp] || len(s.peers) >= maxSharePeers {
		s.mu.Unlock()
		return false
	}
	for _, x := range s.peers {
		if x.fp == p.fp {
			s.mu.Unlock()
			return false
		}
	}
	delete(s.pendingFP, p.fp)
	s.peers = append(s.peers, p)
	count := len(s.peers)
	s.status.Phase = PhaseConnected
	s.status.CodeUsed = true
	s.status.Peers = s.peersLocked()
	s.status.PeerCount = count
	s.refreshLegacyLocked()
	s.status.Message = fmt.Sprintf("已连接 %d 台设备，仍可继续接入新设备", count)
	st := s.status
	s.mu.Unlock()
	s.emit(st)
	return true
}

// removePeer 在单台访问端断开后更新在线列表与阶段：
// 仍有设备在线保持 connected；全部断开且码未过期回到 waiting；码已过期则结束会话。
func (s *ShareSession) removePeer(p *sharePeer) {
	s.mu.Lock()
	idx := -1
	for i, x := range s.peers {
		if x == p {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return
	}
	s.peers = append(s.peers[:idx], s.peers[idx+1:]...)
	count := len(s.peers)
	if count == 0 {
		if s.expired {
			s.mu.Unlock()
			s.fail("连接码已过期，请重新生成")
			return
		}
		s.status.Phase = PhaseWaiting
		s.status.Peers = []PeerInfo{}
		s.status.PeerCount = 0
		s.refreshLegacyLocked()
		s.status.Message = "对端已断开，等待新的访问端接入"
		st := s.status
		s.mu.Unlock()
		s.emit(st)
		return
	}
	s.status.Peers = s.peersLocked()
	s.status.PeerCount = count
	s.refreshLegacyLocked()
	s.status.Message = fmt.Sprintf("已连接 %d 台设备，仍可继续接入新设备", count)
	st := s.status
	s.mu.Unlock()
	s.emit(st)
}

func (s *ShareSession) serve(protoName string) {
	defer close(s.done)
	defer s.g.cleanup()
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
	go s.acceptTCP(protoName)
	go s.acceptUDP(protoName)
	<-s.stop
}

// servePeer 单台访问端的转发循环：隧道结束后关闭其连接并更新在线列表。
func (s *ShareSession) servePeer(p *sharePeer, protoName string) {
	defer func() {
		if p.mc != nil {
			_ = p.mc.Close()
		}
		if p.tc != nil {
			_ = p.tc.Close()
		}
		if p.lm != nil {
			_ = p.lm.Close()
		}
		s.removePeer(p)
	}()
	target := localServiceAddr(s.cfg.LocalHost, s.cfg.LocalPort)
	enableTCP := protoName == "tcp" || protoName == "both"
	enableUDP := protoName == "udp" || protoName == "both"
	go serveTunnelTCP(p.mc, target, enableTCP)
	go serveTunnelUDP(p.dg, target, enableUDP)
	<-p.mc.Done()
}

// ApplyReceipt 接受访问端回传的回执码（HQ2-），向该访问端的候选地址主动打洞。
// waiting 与 connected 状态下都可提交，同一会话按访问端证书指纹去重后支持多次提交，
// 每份回执对应接入一台新设备。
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
	fpHex := hex.EncodeToString(fp[:])

	s.mu.Lock()
	if s.stopped() || s.expired {
		s.mu.Unlock()
		return errors.New("共享端当前不在可接受回执码的状态")
	}
	if s.status.Phase != PhaseWaiting && s.status.Phase != PhaseConnected {
		s.mu.Unlock()
		return errors.New("共享端当前不在可接受回执码的状态")
	}
	if s.receipts[fpHex] {
		s.mu.Unlock()
		return errors.New("该回执码已提交过，正在打洞，请勿重复提交")
	}
	if s.pendingFP[fpHex] {
		s.mu.Unlock()
		return errors.New("该设备正在接入，请勿重复提交")
	}
	for _, p := range s.peers {
		if p.fp == fpHex {
			s.mu.Unlock()
			return errors.New("该设备已连接，无需重复提交回执码")
		}
	}
	if len(s.peers)+len(s.pendingFP) >= maxSharePeers {
		s.mu.Unlock()
		return fmt.Errorf("已达到最大接入设备数（%d 台），无法再接入新设备", maxSharePeers)
	}
	s.receipts[fpHex] = true
	done := make(chan struct{})
	s.receiptDone[fpHex] = done
	s.status.Message = "已收到访问端回执码，正在双向打洞…"
	st := s.status
	s.mu.Unlock()

	s.logf("已接受访问端回执码：%d 个目标地址，开始反向打洞", len(targets))
	s.emit(st)
	go s.punchPeer(targets, done)
	return nil
}

// punchPeer 按回执向该访问端的候选地址周期发送共享端打洞报文，
// 直到该设备接入（stopReceiptPunch 关闭 done）、会话停止或连接码到期。
func (s *ShareSession) punchPeer(targets []*net.UDPAddr, done <-chan struct{}) {
	tick := time.NewTicker(sharePunchInterval)
	defer tick.Stop()
	for {
		for _, t := range targets {
			_, _ = s.uc.WriteToUDP(s.punchPkt, t)
		}
		select {
		case <-s.stop:
			return
		case <-done:
			return
		case <-tick.C:
		}
	}
}

func (s *ShareSession) stopReceiptPunch(fpHex string) {
	s.mu.Lock()
	ch := s.receiptDone[fpHex]
	if ch != nil {
		delete(s.receiptDone, fpHex)
	}
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (s *ShareSession) receiptSubmitted(fpHex string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.receipts[fpHex]
}

func (s *ShareSession) acceptTCP(protoName string) {
	sem := make(chan struct{}, 8)
	var attempts atomic.Int64
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		if attempts.Add(1) > 512 {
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
			s.handleTCP(c, protoName)
		}(c)
	}
}

func (s *ShareSession) handleTCP(c net.Conn, protoName string) {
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
	fpHex := hex.EncodeToString(m.fp[:])
	if !s.reservePeer(fpHex) {
		_ = c.Close()
		return
	}
	added := false
	defer func() {
		if !added {
			s.releasePeer(fpHex)
		}
	}()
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
	p := &sharePeer{
		fp:       fpHex,
		sas:      sas,
		path:     path,
		peerAddr: peerAddr,
		since:    time.Now().Unix(),
		tc:       tc,
		mc:       mc,
		dg:       frag.New(muxDatagram{m: mc}, aeadchan.MaxPlaintext),
	}
	if !s.addPeer(p) {
		_ = tc.Close()
		return
	}
	added = true
	s.stopReceiptPunch(fpHex)
	go s.servePeer(p, protoName)
}

func remoteIP(c net.Conn) net.IP {
	if addr, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		return addr.IP
	}
	return nil
}

// acceptUDP 在共享端打洞套接字上等待访问端的打洞报文（由 link.Router 统一读包后投递）。
// 每台通过 HMAC 认证且未过期的访问端都会启动独立的 RUDP + TLS + AEAD 通道。
func (s *ShareSession) acceptUDP(protoName string) {
	for {
		select {
		case <-s.stop:
			return
		case in := <-s.router.Control():
			if in.From == nil || len(in.Data) != punchLen {
				continue
			}
			m, err := decodePunch(in.Data, s.mac, roleAccess)
			if err != nil || m.id != s.codeID {
				continue
			}
			fpHex := hex.EncodeToString(m.fp[:])
			if !s.reservePeer(fpHex) {
				continue
			}
			from := in.From
			go s.serveUDPPeer(from, m, fpHex, protoName)
		}
	}
}

// serveUDPPeer 与一台访问端建立共享同一打洞端口的 RUDP + TLS + 加密数据报通道。
func (s *ShareSession) serveUDPPeer(from *net.UDPAddr, m *punchMsg, fpHex, protoName string) {
	added := false
	lm := s.router.NewPeer(from)
	defer func() {
		if !added {
			_ = lm.Close()
			s.releasePeer(fpHex)
		}
	}()
	// 回发共享端打洞报文：让访问端确认本端映射地址并进入可靠层握手（发 3 次提升弱网成功率）。
	for i := 0; i < 3; i++ {
		if _, err := s.uc.WriteToUDP(s.punchPkt, from); err != nil {
			return
		}
		if i < 2 {
			time.Sleep(40 * time.Millisecond)
		}
	}
	sess := rudp.NewSession(lm.Endpoint(link.MagicRudp), rudp.RoleServer)
	hctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := sess.Run(hctx)
	cancel()
	if err != nil {
		s.logError("UDP 打洞后可靠层握手失败：%v", err)
		return
	}
	tc, err := tlsServer(rudp.NewConn(sess), s.id, m.fp)
	if err != nil {
		s.logError("UDP 打洞后 TLS 握手失败：%v", err)
		return
	}
	if err := verifyPeerFP(tc, m.fp); err != nil {
		_ = tc.Close()
		return
	}
	secret, err := s.kp.Shared(m.pub)
	if err != nil {
		_ = tc.Close()
		return
	}
	// 使用会话固定的 punchNonce：访问端收到的可能是应答，也可能是共享端按回执
	// 主动发出的打洞报文，两者携带的 nonce 必须相同，数据报密钥才能对上。
	sendKey, recvKey, err := sessionKeys(secret, s.codeID[:], m.nonce[:], s.punchNonce[:], true)
	if err != nil {
		_ = tc.Close()
		return
	}
	ch, err := aeadchan.NewChannel(lm.Endpoint(link.MagicDgram), sendKey, recvKey)
	if err != nil {
		_ = tc.Close()
		return
	}
	path := "UDP 打洞"
	if s.receiptSubmitted(fpHex) {
		path = "UDP 回执打洞"
	}
	sas := tlsutil.SAS(s.psk, s.id.Fingerprint, m.fp)
	p := &sharePeer{
		fp:       fpHex,
		sas:      sas,
		path:     path,
		peerAddr: from.String(),
		since:    time.Now().Unix(),
		tc:       tc,
		mc:       mux.NewServer(tc),
		dg:       frag.New(linkDatagram{ch: ch}, aeadchan.MaxPlaintext),
		lm:       lm,
	}
	if !s.addPeer(p) {
		_ = tc.Close()
		return
	}
	added = true
	s.stopReceiptPunch(fpHex)
	go s.servePeer(p, protoName)
}
