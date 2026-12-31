package relay

import (
	"encoding/binary"
	"errors"
	"hqip/internal/netx"
	"io"
	"net"
	"time"
)

// serverUDPEndpoint 把服务端共享 UDP 套接字适配为单个客户端会话的端点。
type serverUDPEndpoint struct {
	s    *Server
	sess *serverSession
}

func (e *serverUDPEndpoint) SendPacket(p []byte) error {
	addr := e.sess.udpAddr.Load()
	if addr == nil {
		return errors.New("客户端 UDP 地址未知")
	}
	buf := make([]byte, 9+len(p))
	buf[0] = 'U'
	binary.BigEndian.PutUint64(buf[1:], e.sess.sessionID)
	copy(buf[9:], p)
	_, err := e.s.udpSock.WriteToUDP(buf, addr)
	return err
}

func (e *serverUDPEndpoint) ReadPacket(buf []byte, deadline time.Time) (int, error) {
	d := time.Until(deadline)
	if d <= 0 {
		select {
		case p := <-e.sess.udpQ:
			return copy(buf, p), nil
		default:
			return 0, netx.ErrTimeout
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case p := <-e.sess.udpQ:
		return copy(buf, p), nil
	case <-t.C:
		return 0, netx.ErrTimeout
	case <-e.sess.closed:
		return 0, io.EOF
	}
}

func (s *Server) udpVisitorLoop(pb *portBinding) {
	defer s.guard()
	buf := make([]byte, 65535)
	for {
		n, src, err := pb.udpConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		sess := pb.tunnel.sess
		if sess == nil || sess.udpFrag == nil {
			continue
		}
		id := pb.visitors.ID(src)
		pkt := make([]byte, 8+n)
		binary.BigEndian.PutUint32(pkt[0:], pb.tag)
		binary.BigEndian.PutUint32(pkt[4:], id)
		copy(pkt[8:], buf[:n])
		if err := sess.udpFrag.Send(pkt); err != nil {
			continue
		}
		pb.tunnel.bytesIn.Add(uint64(n))
	}
}

func (s *Server) udpLoop(conn *net.UDPConn) {
	defer s.guard()
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 9 || buf[0] != 'U' {
			continue
		}
		sid := binary.BigEndian.Uint64(buf[1:9])
		sess := s.sessionByID(sid)
		if sess == nil || !sess.sameRemoteIP(from) {
			continue
		}
		if !s.allowSessionUDP(sess) {
			continue
		}
		cp := *from
		sess.udpAddr.Store(&cp)
		pkt := make([]byte, n-9)
		copy(pkt, buf[9:n])
		select {
		case sess.udpQ <- pkt:
		default:
			if n := sess.udpQFull.Add(1); n == 1 || n%udpDropLogEvery == 0 {
				s.logf("会话 %s 的 UDP 入站队列已满，累计丢弃 %d 个数据报", sess.id, n)
			}
		}
	}
}

// allowSessionUDP 对单会话 UDP 入站做令牌桶限速；超限时累计计数并按采样间隔记日志，
// 避免异常客户端用 UDP 刷包占满服务端 CPU 与队列。
func (s *Server) allowSessionUDP(sess *serverSession) bool {
	if sess.udpLimiter == nil || sess.udpLimiter.Allow() {
		return true
	}
	if n := sess.udpDrops.Add(1); n == 1 || n%udpDropLogEvery == 0 {
		s.logf("会话 %s 的 UDP 入站超过限速（%d 包/秒），累计丢弃 %d 个数据报",
			sess.id, s.lim.UDPPacketsPerSec, n)
	}
	return false
}

func (s *Server) udpSessionLoop(sess *serverSession) {
	defer s.guard()
	for {
		if sess.udpFrag == nil {
			return
		}
		pkt, err := sess.udpFrag.Recv(time.Second)
		if err != nil {
			if errors.Is(err, netx.ErrTimeout) {
				select {
				case <-sess.closed:
					return
				default:
					continue
				}
			}
			return
		}
		if len(pkt) < 8 {
			continue
		}
		tag := binary.BigEndian.Uint32(pkt[:4])
		id := binary.BigEndian.Uint32(pkt[4:8])
		s.mu.Lock()
		pb := s.byTag[tag]
		s.mu.Unlock()
		if pb == nil {
			continue
		}
		addr := pb.visitors.Addr(id)
		if addr == nil {
			continue
		}
		if _, err := pb.udpConn.WriteToUDP(pkt[8:], addr); err != nil {
			continue
		}
		pb.tunnel.bytesOut.Add(uint64(len(pkt) - 8))
	}
}

// sameRemoteIP 校验 UDP 来源地址与控制连接来源 IP 一致，
// 避免仅凭泄露的 sessionID 从其它来源改写会话回程地址。
func (s *serverSession) sameRemoteIP(from *net.UDPAddr) bool {
	host, _, err := net.SplitHostPort(s.remote)
	if err != nil || from == nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.Equal(from.IP)
}
