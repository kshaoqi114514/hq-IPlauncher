package rudp

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"hqip/internal/netx"
)

// Role 决定握手角色。
type Role int

const (
	// RoleClient 主动发送 SYN。
	RoleClient Role = iota
	// RoleServer 等待 SYN 并回应 SYNACK。
	RoleServer
)

const (
	stateHandshake = iota
	stateEstablished
	stateClosed
)

const (
	maxSendBufBytes = 1 << 20
	maxRecvBuffer   = 1024
	initialCwnd     = 10 * MSS
	deliverQueue    = 512
	maxRetries      = 10
)

type outPacket struct {
	raw   []byte
	size  int
	sent  time.Time
	first time.Time
	tries int
}

// Session 是一条可靠的双向字节流。
type Session struct {
	ep   netx.PacketEndpoint
	role Role

	mu   sync.Mutex
	cond *sync.Cond

	state  int
	err    error
	cookie []byte

	sendSeq     uint64
	recvNext    uint64
	recvBuf     map[uint64][]byte
	sendBuf     map[uint64]*outPacket
	sendBytes   int
	flightBytes int
	peerWindow  uint32

	cwnd     float64
	ssthresh float64
	srtt     float64
	rttvar   float64
	rto      float64

	deliver       chan []byte
	closed        chan struct{}
	handshakeDone chan struct{}
	handshakeOnce sync.Once
	closeOnce     sync.Once
	readBuf       []byte
}

// NewSession 创建会话并启动读写协程。
func NewSession(ep netx.PacketEndpoint, role Role) *Session {
	s := &Session{
		ep:            ep,
		role:          role,
		recvBuf:       make(map[uint64][]byte),
		sendBuf:       make(map[uint64]*outPacket),
		deliver:       make(chan []byte, deliverQueue),
		closed:        make(chan struct{}),
		handshakeDone: make(chan struct{}),
		sendSeq:       1,
		recvNext:      1,
		peerWindow:    1 << 20,
		cwnd:          initialCwnd,
		ssthresh:      1 << 22,
		rto:           0.4,
	}
	s.cond = sync.NewCond(&s.mu)
	go s.readLoop()
	go s.retransmitLoop()
	return s
}

// Run 执行握手。客户端主动发起，服务端等待对端。
func (s *Session) Run(ctx context.Context) error {
	if s.role == RoleServer {
		select {
		case <-s.handshakeDone:
			if s.Established() {
				return nil
			}
			return ErrClosed
		case <-ctx.Done():
			return ctx.Err()
		case <-s.closed:
			return ErrClosed
		}
	}
	cookie := make([]byte, 8)
	if _, err := rand.Read(cookie); err != nil {
		return err
	}
	s.mu.Lock()
	s.cookie = cookie
	s.mu.Unlock()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := s.ep.SendPacket(encodePacket(pktSYN, 0, 0, 0, 0, cookie)); err != nil {
			return err
		}
		select {
		case <-s.handshakeDone:
			if s.Established() {
				return nil
			}
			return ErrClosed
		case <-ctx.Done():
			return ctx.Err()
		case <-s.closed:
			return ErrClosed
		case <-ticker.C:
		}
	}
}

// Established 返回是否已完成握手。
func (s *Session) Established() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == stateEstablished
}

func (s *Session) markHandshakeDone() {
	s.handshakeOnce.Do(func() { close(s.handshakeDone) })
}

func (s *Session) setEstablished() {
	s.mu.Lock()
	if s.state == stateHandshake {
		s.state = stateEstablished
		s.cond.Broadcast()
	}
	s.mu.Unlock()
	s.markHandshakeDone()
}

func (s *Session) shutdown(err error) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.err = err
		s.state = stateClosed
		s.mu.Unlock()
		close(s.closed)
		s.cond.Broadcast()
		s.markHandshakeDone()
	})
}

func (s *Session) readLoop() {
	defer func() {
		if r := recover(); r != nil {
			s.shutdown(errors.New("可靠层内部错误"))
		}
	}()
	buf := make([]byte, HeaderLen+MaxPayload)
	for {
		n, err := s.ep.ReadPacket(buf, time.Now().Add(time.Second))
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
			}
			if errors.Is(err, netx.ErrTimeout) {
				continue
			}
			s.shutdown(err)
			return
		}
		h, payload, err := parsePacket(buf[:n])
		if err != nil {
			continue
		}
		s.handle(h, payload)
	}
}

func (s *Session) recvWindowLocked() uint32 {
	free := cap(s.deliver) - len(s.deliver)
	if free < 0 {
		free = 0
	}
	win := free * MaxPayload
	if win > 1<<20 {
		win = 1 << 20
	}
	return uint32(win)
}

func (s *Session) handle(h header, payload []byte) {
	switch h.typ {
	case pktSYN:
		if s.role != RoleServer {
			return
		}
		s.mu.Lock()
		if s.state != stateHandshake {
			s.mu.Unlock()
			return
		}
		sc := make([]byte, 8)
		_, _ = rand.Read(sc)
		resp := make([]byte, 0, len(payload)+len(sc))
		resp = append(resp, payload...)
		resp = append(resp, sc...)
		win := s.recvWindowLocked()
		s.mu.Unlock()
		_ = s.ep.SendPacket(encodePacket(pktSYNACK, 0, 0, 0, win, resp))
		s.setEstablished()
	case pktSYNACK:
		if s.role != RoleClient {
			return
		}
		s.mu.Lock()
		cookie := s.cookie
		s.mu.Unlock()
		if len(payload) < 8 || !bytes.Equal(payload[:8], cookie) {
			return
		}
		s.setEstablished()
		_ = s.ep.SendPacket(encodePacket(pktACK, 0, 0, 0, 0, nil))
	case pktDATA:
		s.setEstablished()
		s.handleData(h, payload)
		s.sendAck()
	case pktACK:
		s.handleAck(h.ack, h.ackBits)
		if h.window > 0 {
			s.mu.Lock()
			s.peerWindow = h.window
			s.mu.Unlock()
		}
		s.flush()
	case pktFIN, pktRST:
		s.shutdown(io.EOF)
	case pktPING:
		s.mu.Lock()
		win := s.recvWindowLocked()
		s.mu.Unlock()
		_ = s.ep.SendPacket(encodePacket(pktACK, 0, 0, 0, win, nil))
	}
}

func (s *Session) handleData(h header, payload []byte) {
	s.mu.Lock()
	if s.state == stateClosed {
		s.mu.Unlock()
		return
	}
	if h.seq < s.recvNext || h.seq-s.recvNext > maxRecvBuffer {
		s.mu.Unlock()
		return
	}
	if _, ok := s.recvBuf[h.seq]; ok {
		s.mu.Unlock()
		return
	}
	if len(s.recvBuf) >= maxRecvBuffer {
		s.mu.Unlock()
		return
	}
	cp := make([]byte, len(payload))
	copy(cp, payload)
	s.recvBuf[h.seq] = cp
	var ready [][]byte
	for {
		p, ok := s.recvBuf[s.recvNext]
		if !ok {
			break
		}
		delete(s.recvBuf, s.recvNext)
		s.recvNext++
		ready = append(ready, p)
	}
	s.mu.Unlock()
	for _, p := range ready {
		select {
		case s.deliver <- p:
		case <-s.closed:
			return
		}
	}
}

func (s *Session) sendAck() {
	s.mu.Lock()
	ack := s.recvNext - 1
	var bits uint64
	for i := uint64(1); i <= 64; i++ {
		if ack < i {
			break
		}
		if _, ok := s.recvBuf[ack-i]; ok {
			bits |= 1 << (i - 1)
		}
	}
	win := s.recvWindowLocked()
	s.mu.Unlock()
	_ = s.ep.SendPacket(encodePacket(pktACK, 0, ack, bits, win, nil))
}

func (s *Session) handleAck(ack, bits uint64) {
	now := time.Now()
	s.mu.Lock()
	acked := 0
	for seq, p := range s.sendBuf {
		hit := seq <= ack
		if !hit && seq > ack {
			d := seq - ack
			if d <= 64 && bits&(1<<(d-1)) != 0 {
				hit = true
			}
		}
		if !hit {
			continue
		}
		delete(s.sendBuf, seq)
		s.sendBytes -= p.size
		s.flightBytes -= p.size
		if s.flightBytes < 0 {
			s.flightBytes = 0
		}
		acked++
		if p.tries == 0 && !p.first.IsZero() {
			rtt := now.Sub(p.first).Seconds()
			if s.srtt == 0 {
				s.srtt = rtt
				s.rttvar = rtt / 2
			} else {
				diff := math.Abs(s.srtt - rtt)
				s.rttvar = 0.75*s.rttvar + 0.25*diff
				s.srtt = 0.875*s.srtt + 0.125*rtt
			}
			s.rto = math.Max(0.2, math.Min(3, s.srtt+4*s.rttvar))
		}
	}
	if acked > 0 {
		if s.cwnd < s.ssthresh {
			s.cwnd += float64(acked * MSS)
		} else {
			s.cwnd += float64(MSS*MSS) / s.cwnd * float64(acked)
		}
		if s.cwnd > 8<<20 {
			s.cwnd = 8 << 20
		}
		s.cond.Broadcast()
	}
	s.mu.Unlock()
}

func (s *Session) flush() {
	s.mu.Lock()
	if s.state != stateEstablished {
		s.mu.Unlock()
		return
	}
	seqs := make([]uint64, 0, len(s.sendBuf))
	for seq := range s.sendBuf {
		seqs = append(seqs, seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	var toSend [][]byte
	for _, seq := range seqs {
		p := s.sendBuf[seq]
		if !p.sent.IsZero() {
			continue
		}
		if float64(s.flightBytes+p.size) > s.cwnd {
			break
		}
		if s.peerWindow > 0 && s.flightBytes+p.size > int(s.peerWindow) {
			break
		}
		p.sent = time.Now()
		p.first = p.sent
		s.flightBytes += p.size
		toSend = append(toSend, p.raw)
	}
	s.mu.Unlock()
	for _, raw := range toSend {
		_ = s.ep.SendPacket(raw)
	}
}

// Write 将数据切分为报文写入发送缓冲，受拥塞窗口与对端窗口约束。
func (s *Session) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > MaxPayload {
			n = MaxPayload
		}
		if err := s.writeChunk(p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (s *Session) writeChunk(b []byte) error {
	s.mu.Lock()
	for s.sendBytes > maxSendBufBytes && s.state == stateEstablished {
		s.cond.Wait()
	}
	if s.state != stateEstablished {
		err := s.err
		s.mu.Unlock()
		if err != nil {
			return err
		}
		return ErrClosed
	}
	seq := s.sendSeq
	s.sendSeq++
	raw := encodePacket(pktDATA, seq, 0, 0, 0, b)
	s.sendBuf[seq] = &outPacket{raw: raw, size: len(b)}
	s.sendBytes += len(b)
	s.mu.Unlock()
	s.flush()
	return nil
}

func (s *Session) retransmitLoop() {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-t.C:
		}
		now := time.Now()
		var resend [][]byte
		s.mu.Lock()
		if s.state != stateEstablished {
			s.mu.Unlock()
			continue
		}
		rto := s.rto
		if rto < 0.2 {
			rto = 0.2
		}
		loss := false
		for _, p := range s.sendBuf {
			if p.sent.IsZero() {
				continue
			}
			if now.Sub(p.sent) < time.Duration(rto*float64(time.Second)) {
				continue
			}
			if p.tries >= maxRetries {
				s.mu.Unlock()
				s.shutdown(errors.New("可靠连接重传超时"))
				return
			}
			p.tries++
			p.sent = now
			resend = append(resend, p.raw)
			loss = true
		}
		if loss {
			s.ssthresh = math.Max(s.cwnd/2, 4*MSS)
			s.cwnd = s.ssthresh
		}
		s.mu.Unlock()
		for _, raw := range resend {
			_ = s.ep.SendPacket(raw)
		}
	}
}

// Read 读取已按序交付的数据。
func (s *Session) Read(p []byte) (int, error) {
	return s.readDeadline(p, time.Time{})
}

func (s *Session) readDeadline(p []byte, deadline time.Time) (int, error) {
	for {
		s.mu.Lock()
		if len(s.readBuf) > 0 {
			n := copy(p, s.readBuf)
			s.readBuf = s.readBuf[n:]
			s.mu.Unlock()
			return n, nil
		}
		if s.state == stateClosed {
			err := s.err
			s.mu.Unlock()
			if err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		s.mu.Unlock()

		var timer *time.Timer
		var timeout <-chan time.Time
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(d)
			timeout = timer.C
		}
		select {
		case b := <-s.deliver:
			if timer != nil {
				timer.Stop()
			}
			s.mu.Lock()
			s.readBuf = append(s.readBuf, b...)
			s.mu.Unlock()
		case <-timeout:
			return 0, os.ErrDeadlineExceeded
		case <-s.closed:
			if timer != nil {
				timer.Stop()
			}
			s.mu.Lock()
			err := s.err
			s.mu.Unlock()
			if err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
	}
}

// Close 关闭会话并通知对端。
func (s *Session) Close() error {
	s.mu.Lock()
	if s.state == stateClosed {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	_ = s.ep.SendPacket(encodePacket(pktFIN, 0, 0, 0, 0, nil))
	s.shutdown(io.EOF)
	return nil
}

// Conn 把 Session 适配为 net.Conn，供 crypto/tls 使用。
type Conn struct {
	s  *Session
	rd atomic.Int64
	wd atomic.Int64
}

// NewConn 包装会话。
func NewConn(s *Session) *Conn { return &Conn{s: s} }

type staticAddr string

func (a staticAddr) Network() string { return "rudp" }
func (a staticAddr) String() string  { return string(a) }

// Read 实现 net.Conn。
func (c *Conn) Read(p []byte) (int, error) {
	v := c.rd.Load()
	var d time.Time
	if v > 0 {
		d = time.Unix(0, v)
	}
	return c.s.readDeadline(p, d)
}

// Write 实现 net.Conn。
func (c *Conn) Write(p []byte) (int, error) { return c.s.Write(p) }

// Close 实现 net.Conn。
func (c *Conn) Close() error { return c.s.Close() }

// LocalAddr 返回占位地址。
func (c *Conn) LocalAddr() net.Addr { return staticAddr("rudp-local") }

// RemoteAddr 返回占位地址。
func (c *Conn) RemoteAddr() net.Addr { return staticAddr("rudp-peer") }

// SetDeadline 实现 net.Conn。
func (c *Conn) SetDeadline(t time.Time) error {
	c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}

// SetReadDeadline 实现 net.Conn。
func (c *Conn) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		c.rd.Store(0)
	} else {
		c.rd.Store(t.UnixNano())
	}
	return nil
}

// SetWriteDeadline 实现 net.Conn（可靠层写入为缓冲写，忽略写超时）。
func (c *Conn) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		c.wd.Store(0)
	} else {
		c.wd.Store(t.UnixNano())
	}
	return nil
}
