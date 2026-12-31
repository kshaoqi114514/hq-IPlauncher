package relay

import (
	"crypto/tls"
	"fmt"
	"hqip/internal/netx"
	"hqip/internal/proto"
	"hqip/internal/tlsutil"
	"net"
	"time"
)

func (s *Server) handleData(tc *tls.Conn, m *message) {
	sess := s.sessionByID(m.SessionID)
	if sess == nil {
		_ = tc.Close()
		return
	}
	fp, err := tlsutil.PeerFingerprint(tc.ConnectionState())
	if err != nil || fp != sess.fp {
		_ = tc.Close()
		return
	}
	if m.ReqID == "" {
		_ = tc.Close()
		return
	}
	s.mu.Lock()
	p := s.pending[m.ReqID]
	delete(s.pending, m.ReqID)
	s.mu.Unlock()
	if p == nil {
		_ = tc.Close()
		return
	}
	select {
	case p.ch <- tc:
	default:
		_ = tc.Close()
	}
}

func (s *Server) acceptVisitorTCP(pb *portBinding) {
	defer s.guard()
	for {
		vc, err := pb.tcpLn.Accept()
		if err != nil {
			return
		}
		go s.handleVisitorTCP(pb, vc)
	}
}

func (s *Server) handleVisitorTCP(pb *portBinding, vc net.Conn) {
	sess := pb.tunnel.sess
	if sess == nil {
		_ = vc.Close()
		return
	}
	// 全局并发访客上限：满载时直接关闭新连接而不是无限堆积 goroutine。
	select {
	case s.visitorSem <- struct{}{}:
		defer func() { <-s.visitorSem }()
	default:
		_ = vc.Close()
		return
	}
	reqID, err := proto.NewID()
	if err != nil {
		_ = vc.Close()
		return
	}
	p := &pendingVisitor{
		conn:   vc,
		tunnel: pb.tunnel,
		port:   pb.port,
		ch:     make(chan net.Conn, 1),
		fail:   make(chan struct{}),
		at:     time.Now(),
	}
	s.mu.Lock()
	s.pending[reqID] = p
	s.mu.Unlock()
	if err := sess.send(&message{Type: msgOpen, ReqID: reqID, TunnelID: pb.tunnel.id, Port: pb.port}); err != nil {
		s.logf("向客户端 %s 发送打开请求失败：%v", sess.id, err)
		s.removePending(reqID)
		_ = vc.Close()
		return
	}
	select {
	case dc := <-p.ch:
		pb.tunnel.conns.Add(1)
		defer pb.tunnel.conns.Add(-1)
		s.pipe(vc, dc, pb.tunnel)
	case <-p.fail:
		// 客户端已明确回报无法转发，立即断开访客连接，无需等到 visitorTimeout。
		_ = vc.Close()
	case <-time.After(s.lim.VisitorTimeout):
		s.logf("等待客户端 %s 为隧道 %s 建立数据通道超时", sess.id, pb.tunnel.id)
		s.removePending(reqID)
		_ = vc.Close()
	case <-sess.closed:
		s.removePending(reqID)
		_ = vc.Close()
	case <-s.stop:
		s.removePending(reqID)
		_ = vc.Close()
	}
}

// idleConn 在每次读写前刷新截止时间，用于回收长期无流量的访客隧道连接。
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.idle))
	return c.Conn.Read(p)
}

func (c idleConn) Write(p []byte) (int, error) {
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.idle))
	return c.Conn.Write(p)
}

// CloseWrite 透传底层连接的半关闭能力，避免包装后 closeWrite 变成空操作。
func (c idleConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (s *Server) pipe(visitor, data net.Conn, tb *tunnelBinding) {
	visitor = idleConn{Conn: visitor, idle: s.lim.VisitorIdle}
	data = idleConn{Conn: data, idle: s.lim.VisitorIdle}
	logf := func(format string, args ...any) {
		s.logf("访客隧道 %s（%s）%s", tb.name, tb.id, fmt.Sprintf(format, args...))
	}
	in, out := netx.Pipe(visitor, data, "访客", "客户端", logf)
	tb.bytesIn.Add(uint64(in))
	tb.bytesOut.Add(uint64(out))
	_ = visitor.Close()
	_ = data.Close()
}
