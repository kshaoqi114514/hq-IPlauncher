package relay

import (
	"crypto/tls"
	"errors"
	"hqip/internal/netx"
	"hqip/internal/proto"
	"net"
	"strconv"
	"time"
)

// reportOpenFail 向服务端回报本次 open 无法完成，服务端据此立即结束访客等待，
// 不必白等到 visitorTimeout 才断开访客连接。
func (c *Client) reportOpenFail(sess *clientSession, m *message, reason string) {
	if err := sess.send(&message{Type: msgOpenFail, ReqID: m.ReqID, TunnelID: m.TunnelID, Port: m.Port, Error: reason}); err != nil {
		c.logf("回报隧道打开失败时发送消息出错：%v", err)
	}
}

func (c *Client) handleOpen(sess *clientSession, m *message) {
	t := sess.tunnels[m.TunnelID]
	if t == nil {
		c.logf("服务端请求未知隧道 %s，已拒绝", m.TunnelID)
		c.reportOpenFail(sess, m, "客户端未登记该隧道")
		return
	}
	// 外网端口必须落在登记时声明的 [remoteStart, remoteEnd] 内，
	// 防止被控服务端用越界端口让客户端连接范围外的本机服务。
	localPort, ok := udpLocalPort(t.remoteStart, t.remoteEnd, t.localPort, m.Port)
	if !ok {
		c.logf("服务端请求的外网端口 %d 超出隧道范围 %d-%d", m.Port, t.remoteStart, t.remoteEnd)
		c.reportOpenFail(sess, m, "外网端口超出登记范围")
		return
	}
	target := net.JoinHostPort(t.localHost, strconv.Itoa(localPort))
	svc, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		c.logf("无法连接本机服务 %s：%v", target, err)
		c.reportOpenFail(sess, m, "无法连接本机服务")
		return
	}
	dc, err := c.dialData(sess, m)
	if err != nil {
		_ = svc.Close()
		c.logf("数据通道建立失败：%v", err)
		c.reportOpenFail(sess, m, "数据通道建立失败")
		return
	}
	netx.Pipe(svc, dc, "本机 "+target, "服务端", c.logf)
	_ = svc.Close()
	_ = dc.Close()
}

// dialData 优先使用独立数据端口，失败时回退到控制端口（服务端按首帧区分）。
func (c *Client) dialData(sess *clientSession, m *message) (net.Conn, error) {
	host := c.cfg.ServerAddr
	candidates := []string{
		net.JoinHostPort(host, strconv.Itoa(sess.dataPort)),
		net.JoinHostPort(host, strconv.Itoa(c.cfg.ControlPort)),
	}
	var lastErr error = errors.New("数据通道不可用")
	seen := map[string]bool{}
	for _, addr := range candidates {
		if seen[addr] {
			continue
		}
		seen[addr] = true
		raw, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err != nil {
			lastErr = err
			continue
		}
		tc := tls.Client(raw, c.tlsConfig())
		_ = tc.SetDeadline(time.Now().Add(6 * time.Second))
		if err := tc.Handshake(); err != nil {
			_ = raw.Close()
			lastErr = err
			continue
		}
		_ = tc.SetDeadline(time.Time{})
		msg := &message{Type: msgDataHello, SessionID: sess.sessionID, ReqID: m.ReqID, TunnelID: m.TunnelID}
		if err := proto.WriteJSON(tc, msg); err != nil {
			_ = tc.Close()
			lastErr = err
			continue
		}
		return tc, nil
	}
	return nil, lastErr
}
