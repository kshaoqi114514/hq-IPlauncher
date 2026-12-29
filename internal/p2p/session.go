package p2p

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"sync"
	"time"

	"hqip/internal/aeadchan"
	"hqip/internal/mux"
	"hqip/internal/netx"
	"hqip/internal/tlsutil"
)

// maxVisitorUDP 是访问端 / 共享端同时跟踪的 UDP 访客映射上限。
// 达到上限时按最近活跃时间淘汰最旧的一条，绝不静默丢弃新访客的数据报：
// 否则累计 256 个不同源端口（如长时间运行、NAT 映射刷新）后新访客 UDP 会全部丢失。
const maxVisitorUDP = 256

// datagramIO 抽象两种 UDP 承载：UDP 打洞链路或复用连接上的数据报帧。
type datagramIO interface {
	Send(p []byte) error
	Recv(timeout time.Duration) ([]byte, error)
}

type linkDatagram struct{ ch *aeadchan.Channel }

func (l linkDatagram) Send(p []byte) error {
	if len(p) > aeadchan.MaxPlaintext {
		return errors.New("数据报过大")
	}
	return l.ch.Send(p)
}

func (l linkDatagram) Recv(timeout time.Duration) ([]byte, error) {
	p, err := l.ch.Recv(time.Now().Add(timeout))
	if err != nil {
		if errors.Is(err, netx.ErrTimeout) {
			return nil, errDgramTimeout
		}
		return nil, err
	}
	return p, nil
}

type muxDatagram struct{ m *mux.Conn }

func (d muxDatagram) Send(p []byte) error { return d.m.SendDatagram(0, p) }

func (d muxDatagram) Recv(timeout time.Duration) ([]byte, error) {
	dg, err := d.m.RecvDatagram(timeout)
	if err != nil {
		if errors.Is(err, mux.ErrClosed) {
			return nil, io.EOF
		}
		return nil, errDgramTimeout
	}
	if dg.ID != 0 {
		return nil, errDgramTimeout
	}
	return dg.Payload, nil
}

// tlsServer 在已认证的底层连接上完成 TLS 1.3 服务端握手，并固定访问端证书指纹。
func tlsServer(raw net.Conn, id *tlsutil.Identity, peerFP [32]byte) (*tls.Conn, error) {
	cfg := tlsutil.ServerConfig(id, peerFP, nil)
	tc := tls.Server(raw, cfg)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		return nil, errors.New("TLS 握手失败：" + err.Error())
	}
	_ = tc.SetDeadline(time.Time{})
	return tc, nil
}

// tlsClient 在已认证的底层连接上完成 TLS 1.3 客户端握手，并固定共享端证书指纹。
func tlsClient(raw net.Conn, id *tlsutil.Identity, peerFP [32]byte) (*tls.Conn, error) {
	cfg := tlsutil.ClientConfig(id, peerFP, nil)
	tc := tls.Client(raw, cfg)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		return nil, errors.New("TLS 握手失败：" + err.Error())
	}
	_ = tc.SetDeadline(time.Time{})
	return tc, nil
}

// 校验对端证书指纹与打洞阶段声明一致。
func verifyPeerFP(tc *tls.Conn, want [32]byte) error {
	fp, err := tlsutil.PeerFingerprint(tc.ConnectionState())
	if err != nil {
		return err
	}
	if fp != want {
		return errors.New("对端证书指纹与握手声明不一致")
	}
	return nil
}

// proxyTCP 把子流与本地 TCP 服务互连。
func proxyTCP(st *mux.Stream, target string) {
	defer st.Close()
	conn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(conn, st)
		if cw, ok := conn.(*net.TCPConn); ok {
			_ = cw.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(st, conn)
		_ = st.CloseWrite()
	}()
	wg.Wait()
}

// serveLocalTCP 在访问端把本地 TCP 连接映射为子流。
func serveLocalTCP(ln net.Listener, mc *mux.Conn) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			st, err := mc.Open()
			if err != nil {
				return
			}
			done := make(chan struct{}, 2)
			go func() {
				_, _ = io.Copy(st, c)
				_ = st.CloseWrite()
				done <- struct{}{}
			}()
			go func() {
				_, _ = io.Copy(c, st)
				if cw, ok := c.(*net.TCPConn); ok {
					_ = cw.CloseWrite()
				}
				done <- struct{}{}
			}()
			<-done
			<-done
			_ = st.Close()
		}(c)
	}
}

// serveTunnelTCP 在共享端接受子流并连接本机服务。
func serveTunnelTCP(mc *mux.Conn, target string, enabled bool) {
	for {
		st, err := mc.Accept()
		if err != nil {
			return
		}
		if !enabled {
			_ = st.Close()
			continue
		}
		go proxyTCP(st, target)
	}
}

type udpPeer struct {
	conn *net.UDPConn
	last int64
}

// serveTunnelUDP 在共享端把加密数据报转发到本机 UDP 服务。
func serveTunnelUDP(dg datagramIO, target string, enabled bool) {
	if dg == nil || !enabled {
		return
	}
	var mu sync.Mutex
	peers := make(map[uint32]*udpPeer)
	defer func() {
		mu.Lock()
		for _, p := range peers {
			_ = p.conn.Close()
		}
		peers = map[uint32]*udpPeer{}
		mu.Unlock()
	}()
	for {
		pkt, err := dg.Recv(800 * time.Millisecond)
		if err != nil {
			if errors.Is(err, errDgramTimeout) {
				continue
			}
			return
		}
		if len(pkt) < 5 {
			continue
		}
		id := binary.BigEndian.Uint32(pkt[:4])
		payload := pkt[4:]
		mu.Lock()
		p := peers[id]
		if p == nil {
			if len(peers) >= maxVisitorUDP {
				// 访客数达到上限：淘汰最久未活跃的一条（并关闭其上报套接字），
				// 不能直接丢弃新访客的数据报。
				var oldID uint32
				oldest := int64(math.MaxInt64)
				for pid, pp := range peers {
					if pp.last < oldest {
						oldest = pp.last
						oldID = pid
					}
				}
				if op := peers[oldID]; op != nil {
					delete(peers, oldID)
					_ = op.conn.Close()
				}
			}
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
			p = &udpPeer{conn: conn, last: time.Now().Unix()}
			peers[id] = p
			go func(id uint32, p *udpPeer) {
				buf := make([]byte, 65535)
				for {
					_ = p.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
					n, err := p.conn.Read(buf)
					if err != nil {
						break
					}
					out := make([]byte, 4+n)
					binary.BigEndian.PutUint32(out, id)
					copy(out[4:], buf[:n])
					if err := dg.Send(out); err != nil {
						break
					}
				}
				mu.Lock()
				delete(peers, id)
				mu.Unlock()
				_ = p.conn.Close()
			}(id, p)
		}
		p.last = time.Now().Unix()
		mu.Unlock()
		_, _ = p.conn.Write(payload)
	}
}

// visitorUDP 在访问端维护「访客来源地址 ↔ 会话 ID」映射并双向转发。
type visitorUDP struct {
	conn  *net.UDPConn
	dg    datagramIO
	mu    sync.Mutex
	byID  map[uint32]*net.UDPAddr
	bySrc map[string]uint32
	last  map[uint32]int64
	next  uint32
}

func newVisitorUDP(conn *net.UDPConn, dg datagramIO) *visitorUDP {
	v := &visitorUDP{
		conn:  conn,
		dg:    dg,
		byID:  make(map[uint32]*net.UDPAddr),
		bySrc: make(map[string]uint32),
		last:  make(map[uint32]int64),
	}
	go v.readLocal()
	go v.readRemote()
	return v
}

func (v *visitorUDP) readLocal() {
	buf := make([]byte, 65535)
	for {
		n, src, err := v.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		key := src.String()
		v.mu.Lock()
		id, ok := v.bySrc[key]
		if !ok {
			if len(v.bySrc) >= maxVisitorUDP {
				// 达到上限：淘汰最久未活跃的访客映射，为当前新访客腾出位置。
				// 被淘汰的访客之后再发包会按新访客重新建表，不会丢数据。
				oldKey := ""
				oldID := uint32(0)
				oldest := int64(math.MaxInt64)
				for k, sid := range v.bySrc {
					if t := v.last[sid]; t < oldest {
						oldest = t
						oldKey = k
						oldID = sid
					}
				}
				if oldKey != "" {
					delete(v.bySrc, oldKey)
					delete(v.byID, oldID)
					delete(v.last, oldID)
				}
			}
			v.next++
			id = v.next
			v.bySrc[key] = id
			cp := *src
			v.byID[id] = &cp
		}
		v.last[id] = time.Now().Unix()
		v.mu.Unlock()
		out := make([]byte, 4+n)
		binary.BigEndian.PutUint32(out, id)
		copy(out[4:], buf[:n])
		_ = v.dg.Send(out)
	}
}

func (v *visitorUDP) readRemote() {
	for {
		pkt, err := v.dg.Recv(800 * time.Millisecond)
		if err != nil {
			if errors.Is(err, errDgramTimeout) {
				continue
			}
			return
		}
		if len(pkt) < 5 {
			continue
		}
		id := binary.BigEndian.Uint32(pkt[:4])
		v.mu.Lock()
		addr := v.byID[id]
		v.mu.Unlock()
		if addr == nil {
			continue
		}
		_, _ = v.conn.WriteToUDP(pkt[4:], addr)
	}
}

// serveTunnel 在共享端开启 TCP/UDP 转发直到隧道关闭。
func (s *ShareSession) serveTunnel(mc *mux.Conn, dg datagramIO, proto string) {
	target := localServiceAddr(s.cfg.LocalHost, s.cfg.LocalPort)
	enableTCP := proto == "tcp" || proto == "both"
	enableUDP := proto == "udp" || proto == "both"
	go serveTunnelTCP(mc, target, enableTCP)
	go serveTunnelUDP(dg, target, enableUDP)
	<-mc.Done()
}
