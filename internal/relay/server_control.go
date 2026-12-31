package relay

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"hqip/internal/netx"
	"hqip/internal/proto"
	"net"
	"strconv"
	"time"
)

func (s *Server) sendAndClose(c net.Conn, m *message) {
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := proto.WriteJSON(c, m); err != nil {
		s.logf("向 %s 发送握手错误消息失败：%v", c.RemoteAddr(), err)
	}
	_ = c.Close()
}

func (s *Server) readControl(sess *serverSession) {
	defer s.removeClient(sess)
	defer s.guard()
	for {
		var m message
		_ = sess.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		if err := proto.ReadJSON(sess.conn, &m); err != nil {
			return
		}
		switch m.Type {
		case msgRegister:
			s.handleRegister(sess, &m)
		case msgPing:
			if err := sess.send(&message{Type: msgPong}); err != nil {
				return
			}
		case msgDataHello:
			// 数据连接不会走控制通道，忽略。
		case msgOpenFail:
			// 客户端回报本次 open 无法转发（本地服务连不上等），提前结束访客等待。
			s.handleOpenFail(sess, &m)
		default:
			// 忽略未知消息类型而不是断开控制连接：为后续协议扩展保留前向兼容，
			// 旧版本节点收到新消息类型时不应把整条控制链路打断。
			s.logf("客户端 %s 发送了未知控制消息类型 %q，已忽略", sess.id, m.Type)
		}
	}
}

// handleOpenFail 处理客户端回报的“无法转发”：清理 pending 并唤醒访客等待侧立即收尾。
func (s *Server) handleOpenFail(sess *serverSession, m *message) {
	s.mu.Lock()
	p := s.pending[m.ReqID]
	delete(s.pending, m.ReqID)
	s.mu.Unlock()
	if p == nil {
		return
	}
	reason := m.Error
	if reason == "" {
		reason = "客户端无法转发该连接"
	}
	s.logf("客户端 %s 无法转发隧道 %s（外网端口 %d）：%s", sess.id, m.TunnelID, m.Port, reason)
	close(p.fail)
}

func (s *Server) handleRegister(sess *serverSession, m *message) {
	if len(m.Tunnels) > proto.MaxTunnels {
		if err := sess.send(&message{Type: msgError, Error: "隧道数量超出上限"}); err != nil {
			s.logf("向客户端 %s 发送隧道数量超限错误失败：%v", sess.id, err)
		}
		return
	}
	s.dropTunnels(sess)
	results := make([]TunnelResult, 0, len(m.Tunnels))
	seen := make(map[string]bool, len(m.Tunnels))
	for _, spec := range m.Tunnels {
		if spec.ID != "" && seen[spec.ID] {
			results = append(results, TunnelResult{ID: spec.ID, Name: sanitizeTunnelName(spec.Name), Error: "隧道 ID 重复"})
			continue
		}
		if spec.ID != "" {
			seen[spec.ID] = true
		}
		results = append(results, s.addTunnel(sess, spec))
	}
	if err := sess.send(&message{Type: msgRegistered, Result: results}); err != nil {
		s.logf("向客户端 %s 发送隧道登记结果失败：%v", sess.id, err)
		return
	}
	s.pushStats()
}

func (s *Server) addTunnel(sess *serverSession, spec TunnelSpec) TunnelResult {
	// 隧道 ID 与名称来自对端上报：ID 只允许安全字符；名称清洗掉控制字符并截断，
	// 防止超长/换行文本污染服务端日志、状态快照与界面。
	name := sanitizeTunnelName(spec.Name)
	res := TunnelResult{ID: spec.ID, Name: name}
	protoName, err := proto.NormalizeProto(spec.Proto)
	if err != nil || !proto.ValidTunnelID(spec.ID) {
		res.Error = "隧道参数不合法"
		return res
	}
	if !proto.ValidPort(spec.LocalPort) || !proto.ValidHost(spec.LocalHost) {
		res.Error = "内网地址不合法"
		return res
	}
	start, end := spec.RemoteStart, spec.RemoteEnd
	if start == 0 {
		start = s.cfg.PortStart
	}
	if end == 0 {
		end = start
	}
	if err := proto.ValidatePortRange(start, end); err != nil {
		res.Error = err.Error()
		return res
	}
	if start < s.cfg.PortStart || end > s.cfg.PortEnd {
		res.Error = fmt.Sprintf("外网端口必须在 %d-%d 范围内", s.cfg.PortStart, s.cfg.PortEnd)
		return res
	}
	if end-start+1 > s.lim.MaxPortsPerTunnel {
		res.Error = "单条隧道端口数量超出上限"
		return res
	}

	// 第一步：持锁校验并预占端口区间，阻止并发登记抢占同一端口。
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		res.Error = "服务端已关闭"
		return res
	}
	for p := start; p <= end; p++ {
		if _, used := s.usedPorts[p]; used {
			s.mu.Unlock()
			res.Error = fmt.Sprintf("外网端口 %d 已被占用", p)
			return res
		}
	}
	for p := start; p <= end; p++ {
		s.usedPorts[p] = spec.ID
	}
	host := s.cfg.ListenHost
	s.mu.Unlock()

	releaseReserved := func() {
		s.mu.Lock()
		for p := start; p <= end; p++ {
			delete(s.usedPorts, p)
		}
		s.mu.Unlock()
	}
	closeBindings := func(pbs []*portBinding) {
		for _, pb := range pbs {
			if pb.tcpLn != nil {
				_ = pb.tcpLn.Close()
			}
			if pb.udpConn != nil {
				_ = pb.udpConn.Close()
			}
		}
	}

	// 第二步：锁外完成监听，避免系统调用（net.Listen / ListenUDP）阻塞全局状态访问。
	tb := &tunnelBinding{id: spec.ID, name: name, spec: spec, sess: sess}
	created := make([]*portBinding, 0, end-start+1)
	for p := start; p <= end; p++ {
		pb := &portBinding{
			port:     p,
			tunnel:   tb,
			visitors: netx.NewVisitorTable(s.lim.MaxVisitorUDP),
		}
		if protoName == "tcp" || protoName == "both" {
			ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(p)))
			if err != nil {
				closeBindings(append(created, pb))
				releaseReserved()
				res.Error = fmt.Sprintf("外网端口 %d/TCP 监听失败", p)
				return res
			}
			pb.tcpLn = ln
		}
		if protoName == "udp" || protoName == "both" {
			ua, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, strconv.Itoa(p)))
			if err == nil {
				var uc *net.UDPConn
				uc, err = net.ListenUDP("udp4", ua)
				if err == nil {
					pb.udpConn = uc
				}
			}
			if err != nil {
				closeBindings(append(created, pb))
				releaseReserved()
				res.Error = fmt.Sprintf("外网端口 %d/UDP 监听失败", p)
				return res
			}
		}
		created = append(created, pb)
	}

	// 第三步：持锁提交。若监听期间服务端关闭或会话已注销，则释放资源并返回失败。
	s.mu.Lock()
	if s.closed || s.clients[sess.id] != sess {
		s.mu.Unlock()
		closeBindings(created)
		releaseReserved()
		res.Error = "服务端已关闭"
		return res
	}
	for _, pb := range created {
		pb.tag = s.uniqueTagLocked()
		s.byTag[pb.tag] = pb
		tb.ports = append(tb.ports, pb)
		res.Ports = append(res.Ports, PortMap{External: pb.port, Tag: pb.tag})
	}
	sess.tunnels[spec.ID] = tb
	s.mu.Unlock()

	for _, pb := range created {
		pb := pb
		if pb.tcpLn != nil {
			go s.acceptVisitorTCP(pb)
		}
		if pb.udpConn != nil {
			go s.udpVisitorLoop(pb)
		}
	}
	res.RemoteStart, res.RemoteEnd = start, end
	s.logf("客户端 %s 登记隧道 %s（%s），外网端口 %d-%d", sess.id, name, spec.ID, start, end)
	return res
}

func (s *Server) uniqueTagLocked() uint32 {
	for {
		var b [4]byte
		_, _ = rand.Read(b[:])
		tag := binary.BigEndian.Uint32(b[:])
		if tag == 0 {
			continue
		}
		if _, ok := s.byTag[tag]; !ok {
			return tag
		}
	}
}

func (s *Server) dropTunnels(sess *serverSession) {
	s.mu.Lock()
	var drop []*tunnelBinding
	for id, tb := range sess.tunnels {
		drop = append(drop, tb)
		delete(sess.tunnels, id)
	}
	var pend []*pendingVisitor
	for req, p := range s.pending {
		if p.tunnel.sess == sess {
			pend = append(pend, p)
			delete(s.pending, req)
		}
	}
	s.mu.Unlock()
	for _, tb := range drop {
		s.closeTunnel(tb)
	}
	for _, p := range pend {
		_ = p.conn.Close()
	}
}

func (s *Server) closeTunnel(tb *tunnelBinding) {
	s.mu.Lock()
	for _, pb := range tb.ports {
		if pb.tcpLn != nil {
			_ = pb.tcpLn.Close()
		}
		if pb.udpConn != nil {
			_ = pb.udpConn.Close()
		}
		delete(s.usedPorts, pb.port)
		delete(s.byTag, pb.tag)
	}
	s.mu.Unlock()
}

func (s *Server) removeClient(sess *serverSession) {
	s.mu.Lock()
	if _, ok := s.clients[sess.id]; !ok {
		s.mu.Unlock()
		return
	}
	delete(s.clients, sess.id)
	delete(s.bySession, sess.sessionID)
	s.mu.Unlock()
	s.dropTunnels(sess)
	sess.close()
	s.logf("客户端 %s 已断开", sess.id)
}

func (s *Server) sessionByID(id uint64) *serverSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bySession[id]
}

func (s *Server) removePending(reqID string) {
	s.mu.Lock()
	delete(s.pending, reqID)
	s.mu.Unlock()
}
