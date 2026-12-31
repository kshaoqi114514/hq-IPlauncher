package relay

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hqip/internal/aeadchan"
	"hqip/internal/frag"
	"hqip/internal/netx"
	"net"
	"strconv"
	"sync"
	"time"
)

type clientUDPConn struct {
	conn *net.UDPConn
	tag  uint32
	id   uint32
}

// udpRoute 是一个 UDP 外网标签到本机目标端口的映射。
// 端口范围隧道中每个外网端口对应不同标签与本机端口，不能统一落到起始端口。
type udpRoute struct {
	tunnel    *clientTunnel
	localPort int
}

func (c *Client) startUDP(sess *clientSession, kp *aeadchan.KeyPair, nonce []byte, welcome *message) error {
	serverPub, err := base64.RawURLEncoding.DecodeString(welcome.ServerKey)
	if err != nil || len(serverPub) != 32 {
		return errors.New("服务端公钥不合法")
	}
	serverNonce, err := base64.RawURLEncoding.DecodeString(welcome.ServerNonce)
	if err != nil || len(serverNonce) != 16 {
		return errors.New("服务端 nonce 不合法")
	}
	secret, err := kp.Shared(serverPub)
	if err != nil {
		return err
	}
	salt := append(append([]byte{}, nonce...), serverNonce...)
	c2s, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/relay/c2s")
	if err != nil {
		return err
	}
	s2c, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/relay/s2c")
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(c.cfg.ServerAddr, strconv.Itoa(sess.dataPort))
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	conn, err := net.DialUDP("udp4", nil, ua)
	if err != nil {
		return err
	}
	ep := &clientUDPEndpoint{conn: conn, sid: sess.sessionID}
	ch, err := aeadchan.NewChannel(ep, c2s, s2c)
	if err != nil {
		_ = conn.Close()
		return err
	}
	sess.udp = ch
	sess.udpFrag = frag.New(relayChanTransport{ch: ch}, aeadchan.MaxPlaintext)
	sess.udpConn = conn
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		_ = ch.Send(nil)
		for {
			select {
			case <-sess.closed:
				return
			case <-t.C:
				if err := ch.Send(nil); err != nil {
					return
				}
			}
		}
	}()
	return nil
}

type clientUDPEndpoint struct {
	conn *net.UDPConn
	sid  uint64
}

func (e *clientUDPEndpoint) SendPacket(p []byte) error {
	buf := make([]byte, 9+len(p))
	buf[0] = 'U'
	binary.BigEndian.PutUint64(buf[1:], e.sid)
	copy(buf[9:], p)
	_, err := e.conn.Write(buf)
	return err
}

func (e *clientUDPEndpoint) ReadPacket(buf []byte, deadline time.Time) (int, error) {
	_ = e.conn.SetReadDeadline(deadline)
	tmp := make([]byte, 2048)
	for {
		n, err := e.conn.Read(tmp)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return 0, netx.ErrTimeout
			}
			return 0, err
		}
		if n < 9 || tmp[0] != 'U' || binary.BigEndian.Uint64(tmp[1:9]) != e.sid {
			continue
		}
		return copy(buf, tmp[9:n]), nil
	}
}

func (c *Client) udpLoop(sess *clientSession) {
	defer c.guard()
	if sess.udpFrag == nil {
		return
	}
	type key struct {
		tag uint32
		id  uint32
	}
	conns := make(map[key]*clientUDPConn)
	var mu sync.Mutex
	for {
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
		k := key{tag: tag, id: id}
		mu.Lock()
		uc := conns[k]
		if uc == nil {
			route, ok := sess.byTag[tag]
			if !ok || route.tunnel == nil {
				mu.Unlock()
				continue
			}
			target := net.JoinHostPort(route.tunnel.localHost, strconv.Itoa(route.localPort))
			raddr, err := net.ResolveUDPAddr("udp", target)
			if err != nil {
				mu.Unlock()
				continue
			}
			conn, err := net.DialUDP("udp", nil, raddr)
			if err != nil {
				mu.Unlock()
				continue
			}
			uc = &clientUDPConn{conn: conn, tag: tag, id: id}
			conns[k] = uc
			go func(k key, uc *clientUDPConn) {
				buf := make([]byte, 65535)
				for {
					_ = uc.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
					n, err := uc.conn.Read(buf)
					if err != nil {
						break
					}
					out := make([]byte, 8+n)
					binary.BigEndian.PutUint32(out[0:], uc.tag)
					binary.BigEndian.PutUint32(out[4:], uc.id)
					copy(out[8:], buf[:n])
					if err := sess.udpFrag.Send(out); err != nil {
						break
					}
				}
				mu.Lock()
				delete(conns, k)
				mu.Unlock()
				_ = uc.conn.Close()
			}(k, uc)
		}
		mu.Unlock()
		_, _ = uc.conn.Write(pkt[8:])
	}
}

// udpLocalPort 按端口偏移把外网端口换算成本机端口：
// 外网端口必须落在 [remoteStart, remoteEnd] 内，且换算结果必须在合法端口范围内。
func udpLocalPort(remoteStart, remoteEnd, localPort, external int) (int, bool) {
	if external < remoteStart || external > remoteEnd {
		return 0, false
	}
	port := localPort + (external - remoteStart)
	if port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

// relayChanTransport 把 aeadchan.Channel 适配为 frag.Transport。
type relayChanTransport struct {
	ch *aeadchan.Channel
}

func (t relayChanTransport) Send(p []byte) error { return t.ch.Send(p) }

func (t relayChanTransport) Recv(timeout time.Duration) ([]byte, error) {
	return t.ch.Recv(time.Now().Add(timeout))
}
