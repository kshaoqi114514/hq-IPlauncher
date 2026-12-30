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
// 独立模式下 Mux 自行读取套接字（访问端、旧路径）；
// 共享模式下由 Router 统一读取并按来源地址路由到不同 Mux（共享端多设备并发）。
type Mux struct {
	conn *net.UDPConn
	peer atomic.Pointer[net.UDPAddr]

	// router 非 nil 时表示本 Mux 是 Router 下的一个路由目标：
	// 读取由 Router 完成，Close 只摘除路由，不关闭共享套接字。
	router *Router
	key    string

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

// Close 停止分发并关闭套接字；Router 模式下的 Mux 只摘除路由。
func (m *Mux) Close() error {
	m.closeOnce.Do(func() {
		close(m.closed)
		if m.router != nil {
			m.router.detach(m.key, m)
			return
		}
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

// Inbound 是 Router 收到的非加密控制报文（例如共享端的打洞报文）。
type Inbound struct {
	From *net.UDPAddr
	Data []byte
}

// Router 独占一个 UDP 套接字，按来源地址把 'R'/'D' 数据报分发给不同的 Mux，
// 使共享端可以在同一个打洞端口上同时服务多台访问端的 RUDP + AEAD 通道。
// 其他首字节的报文（如打洞报文 'H'）原样投递到 Control() 通道，由上层处理。
type Router struct {
	conn      *net.UDPConn
	ctrlQ     chan Inbound
	mu        sync.Mutex
	routes    map[string]*Mux
	closed    chan struct{}
	closeOnce sync.Once
	readDone  chan struct{}
}

// NewRouter 创建分发器并启动唯一读协程。
func NewRouter(conn *net.UDPConn) *Router {
	r := &Router{
		conn:     conn,
		ctrlQ:    make(chan Inbound, 64),
		routes:   make(map[string]*Mux),
		closed:   make(chan struct{}),
		readDone: make(chan struct{}),
	}
	go r.readLoop()
	return r
}

// Control 返回控制报文通道。
func (r *Router) Control() <-chan Inbound { return r.ctrlQ }

// NewPeer 为指定对端地址创建路由目标（Mux）。
// 同一地址重复创建会替换旧路由，旧路由的读通道不再收到数据。
func (r *Router) NewPeer(peer *net.UDPAddr) *Mux {
	cp := *peer
	m := &Mux{
		conn:     r.conn,
		router:   r,
		key:      peer.String(),
		rudpQ:    make(chan []byte, queueSize),
		dgramQ:   make(chan []byte, queueSize),
		closed:   make(chan struct{}),
		readDone: make(chan struct{}),
	}
	m.peer.Store(&cp)
	r.mu.Lock()
	r.routes[m.key] = m
	r.mu.Unlock()
	go m.keepaliveLoop()
	return m
}

func (r *Router) detach(key string, m *Mux) {
	r.mu.Lock()
	if r.routes[key] == m {
		delete(r.routes, key)
	}
	r.mu.Unlock()
}

// Close 关闭分发器与底层套接字。
func (r *Router) Close() error {
	r.closeOnce.Do(func() {
		close(r.closed)
		_ = r.conn.Close()
	})
	return nil
}

func (r *Router) readLoop() {
	defer close(r.readDone)
	defer func() {
		if recover() != nil {
			_ = r.Close()
		}
	}()
	buf := make([]byte, maxPacket)
	for {
		_ = r.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, from, err := r.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-r.closed:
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
		if buf[0] == MagicPing {
			_, _ = r.conn.WriteToUDP([]byte{MagicPing}, from)
			continue
		}
		if buf[0] == MagicRudp || buf[0] == MagicDgram {
			r.mu.Lock()
			m := r.routes[from.String()]
			r.mu.Unlock()
			if m == nil {
				continue
			}
			m.lastRecv.Store(time.Now().UnixNano())
			pkt := make([]byte, n-1)
			copy(pkt, buf[1:n])
			q := m.rudpQ
			if buf[0] == MagicDgram {
				q = m.dgramQ
			}
			select {
			case q <- pkt:
			default: // 队列满即丢弃，可靠层会重传，实时数据报宁可丢弃
			}
			continue
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		cp := *from
		select {
		case r.ctrlQ <- Inbound{From: &cp, Data: data}:
		default: // 控制通道积压时丢弃旧报文，等待对端重发
		}
	}
}
