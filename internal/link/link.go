// Package link 在单个 UDP 套接字上按首字节分发不同用途的数据报，
// 使可靠传输、加密数据报与保活可以共用同一个 NAT 映射。
package link

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"hqip/internal/netx"
)

// 分发魔数（每个数据报的首字节）。
const (
	MagicRudp  byte = 'R'
	MagicDgram byte = 'D'
	MagicPing  byte = 'P'
)

const (
	queueSize  = 512
	maxPacket  = 2048
	pingPeriod = 15 * time.Second
)

var errClosed = errors.New("链路已关闭")

// Mux 持有 UDP 套接字与对端地址，负责读写分发。
type Mux struct {
	conn *net.UDPConn
	peer atomic.Pointer[net.UDPAddr]

	rudpQ  chan []byte
	dgramQ chan []byte

	closed    chan struct{}
	closeOnce sync.Once
	readDone  chan struct{}
	lastRecv  atomic.Int64
}

// New 创建分发器；peer 为 nil 时忽略所有入站包。
func New(conn *net.UDPConn, peer *net.UDPAddr) *Mux {
	m := &Mux{
		conn:     conn,
		rudpQ:    make(chan []byte, queueSize),
		dgramQ:   make(chan []byte, queueSize),
		closed:   make(chan struct{}),
		readDone: make(chan struct{}),
	}
	if peer != nil {
		m.peer.Store(peer)
	}
	go m.readLoop()
	go m.keepaliveLoop()
	return m
}

// SetPeer 设置（或切换）对端地址。
func (m *Mux) SetPeer(addr *net.UDPAddr) { m.peer.Store(addr) }

// Peer 返回当前对端地址。
func (m *Mux) Peer() *net.UDPAddr {
	p := m.peer.Load()
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// Conn 返回底层 UDP 套接字（仅供读取本地地址等只读用途）。
func (m *Mux) Conn() *net.UDPConn { return m.conn }

func (m *Mux) readLoop() {
	defer close(m.readDone)
	defer func() {
		if r := recover(); r != nil {
			_ = m.Close()
		}
	}()
	buf := make([]byte, maxPacket)
	for {
		_ = m.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, from, err := m.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-m.closed:
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n < 1 {
			continue
		}
		peer := m.peer.Load()
		if peer == nil || !sameAddr(peer, from) {
			continue // 未认证来源，直接丢弃
		}
		m.lastRecv.Store(time.Now().UnixNano())
		pkt := make([]byte, n-1)
		copy(pkt, buf[1:n])
		switch buf[0] {
		case MagicRudp:
			select {
			case m.rudpQ <- pkt:
			default: // 队列满即丢弃，可靠层会重传
			}
		case MagicDgram:
			select {
			case m.dgramQ <- pkt:
			default: // 实时数据报宁可丢弃也不阻塞
			}
		case MagicPing:
			out := make([]byte, 1)
			out[0] = MagicPing
			_, _ = m.conn.WriteToUDP(out, from)
		}
	}
}

func (m *Mux) keepaliveLoop() {
	t := time.NewTicker(pingPeriod)
	defer t.Stop()
	for {
		select {
		case <-m.closed:
			return
		case <-t.C:
			peer := m.peer.Load()
			if peer == nil {
				continue
			}
			pkt := []byte{MagicPing}
			_, _ = m.conn.WriteToUDP(pkt, peer)
		}
	}
}

func sameAddr(a, b *net.UDPAddr) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Port != b.Port || !a.IP.Equal(b.IP) {
		return false
	}
	return true
}

// Close 停止分发并关闭套接字。
func (m *Mux) Close() error {
	m.closeOnce.Do(func() {
		close(m.closed)
		_ = m.conn.Close()
	})
	return nil
}

// Endpoint 返回某种用途的端点。
func (m *Mux) Endpoint(kind byte) *Endpoint { return &Endpoint{m: m, kind: kind} }

// Endpoint 实现 netx.PacketEndpoint。
type Endpoint struct {
	m    *Mux
	kind byte
}

// SendPacket 加上魔数后发送。
func (e *Endpoint) SendPacket(p []byte) error {
	if len(p) == 0 || len(p) > maxPacket-1 {
		return errors.New("数据报长度不合法")
	}
	peer := e.m.peer.Load()
	if peer == nil {
		return errors.New("对端地址未就绪")
	}
	buf := make([]byte, len(p)+1)
	buf[0] = e.kind
	copy(buf[1:], p)
	_, err := e.m.conn.WriteToUDP(buf, peer)
	return err
}

// ReadPacket 等待对应队列的数据报。
func (e *Endpoint) ReadPacket(buf []byte, deadline time.Time) (int, error) {
	var q chan []byte
	switch e.kind {
	case MagicRudp:
		q = e.m.rudpQ
	case MagicDgram:
		q = e.m.dgramQ
	default:
		return 0, errors.New("未知端点类型")
	}
	d := time.Until(deadline)
	if d <= 0 {
		select {
		case p := <-q:
			return copy(buf, p), nil
		case <-e.m.closed:
			return 0, io.EOF
		default:
			return 0, netx.ErrTimeout
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case p := <-q:
		return copy(buf, p), nil
	case <-timer.C:
		return 0, netx.ErrTimeout
	case <-e.m.closed:
		return 0, io.EOF
	}
}

// LastRecv 返回最后一次收到对端数据的时间。
func (m *Mux) LastRecv() time.Time {
	v := m.lastRecv.Load()
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(0, v)
}
