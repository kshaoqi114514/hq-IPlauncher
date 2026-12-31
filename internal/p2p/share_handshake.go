package p2p

import (
	"context"
	"encoding/hex"
	"hqip/internal/aeadchan"
	"hqip/internal/frag"
	"hqip/internal/link"
	"hqip/internal/mux"
	"hqip/internal/rudp"
	"hqip/internal/tlsutil"
	"io"
	"net"
	"sync/atomic"
	"time"
)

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
	go serveTunnelTCP(p.mc, target, enableTCP, s.logf)
	go serveTunnelUDP(p.dg, target, enableUDP, s.logf)
	<-p.mc.Done()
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
