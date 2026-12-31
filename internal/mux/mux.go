// Package mux 是自研的字节流多路复用层：在一条可靠连接（TLS over TCP 或 TLS over RUDP）
// 上承载多条独立子流，带每流流控。帧格式固定为 8 字节头 + 载荷。
package mux

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const (
	hdrLen          = 8
	maxFramePayload = 16 << 10
	maxStreamBuf    = 1 << 20
	initialWindow   = 256 << 10
	maxStreams      = 256
	maxDatagrams    = 256
	// writeTimeout 限制单帧写底层连接的阻塞时长，避免慢/死对端卡住整条复用连接。
	writeTimeout = 10 * time.Second
)

const (
	frameOpen   byte = 1
	frameData   byte = 2
	frameClose  byte = 3
	frameWindow byte = 4
	frameDgram  byte = 5
	framePing   byte = 6
	framePong   byte = 7
)

var (
	// ErrClosed 表示多路复用连接已关闭。
	ErrClosed = errors.New("多路复用连接已关闭")
	// ErrStreamClosed 表示子流已关闭。
	ErrStreamClosed = errors.New("子流已关闭")
	errTooMany      = errors.New("并发子流过多")
	errFrame        = errors.New("多路复用帧不合法")
)

// Datagram 是承载在复用连接上的数据报（用于无 UDP 链路时的 UDP 回退）。
type Datagram struct {
	ID      uint32
	Payload []byte
}

// Conn 是多路复用连接。
type Conn struct {
	c      io.ReadWriteCloser
	client bool
	nextID uint32

	mu      sync.Mutex
	streams map[uint32]*Stream
	closed  bool

	wmu sync.Mutex

	accept chan *Stream
	dgram  chan Datagram

	done      chan struct{}
	closeOnce sync.Once
}

// NewClient 创建主动打开子流的一端。
func NewClient(c io.ReadWriteCloser) *Conn {
	conn := &Conn{
		c:       c,
		client:  true,
		nextID:  1,
		streams: make(map[uint32]*Stream),
		accept:  make(chan *Stream, 128),
		dgram:   make(chan Datagram, maxDatagrams),
		done:    make(chan struct{}),
	}
	go conn.readLoop()
	return conn
}

// NewServer 创建被动接受子流的一端。
func NewServer(c io.ReadWriteCloser) *Conn {
	conn := NewClient(c)
	conn.client = false
	conn.nextID = 2
	return conn
}

// addr 是子流的占位地址。
type addr string

func (a addr) Network() string { return "mux" }
func (a addr) String() string  { return string(a) }

var errDeadline = os.ErrDeadlineExceeded

// Done 在连接关闭时关闭。
func (m *Conn) Done() <-chan struct{} { return m.done }

func (m *Conn) writeFrame(typ byte, id uint32, payload []byte) error {
	if len(payload) > maxFramePayload {
		return errFrame
	}
	buf := make([]byte, hdrLen+len(payload))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:], id)
	binary.BigEndian.PutUint16(buf[5:], uint16(len(payload)))
	copy(buf[hdrLen:], payload)
	m.wmu.Lock()
	defer m.wmu.Unlock()
	select {
	case <-m.done:
		return ErrClosed
	default:
	}
	// 底层连接支持写超时时强制设置截止时间，防止对端不读导致写协程永久阻塞。
	if dw, ok := m.c.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = dw.SetWriteDeadline(time.Now().Add(writeTimeout))
	}
	n, err := m.c.Write(buf)
	if err == nil && n != len(buf) {
		return io.ErrShortWrite
	}
	return err
}

func (m *Conn) readLoop() {
	defer func() {
		if r := recover(); r != nil {
			m.Close()
		}
	}()
	for {
		var hdr [hdrLen]byte
		if _, err := io.ReadFull(m.c, hdr[:]); err != nil {
			m.Close()
			return
		}
		typ := hdr[0]
		id := binary.BigEndian.Uint32(hdr[1:])
		n := binary.BigEndian.Uint16(hdr[5:])
		if int(n) > maxFramePayload || id > 1<<20 {
			m.Close()
			return
		}
		payload := make([]byte, n)
		if n > 0 {
			if _, err := io.ReadFull(m.c, payload); err != nil {
				m.Close()
				return
			}
		}
		if !m.dispatch(typ, id, payload) {
			m.Close()
			return
		}
	}
}

func (m *Conn) stream(id uint32) *Stream {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streams[id]
}

func (m *Conn) dispatch(typ byte, id uint32, payload []byte) bool {
	switch typ {
	case frameOpen:
		st := newStream(m, id)
		m.mu.Lock()
		if m.closed || len(m.streams) >= maxStreams || m.streams[id] != nil {
			m.mu.Unlock()
			// 超限或重复 ID：只拒绝这一条子流，不牵连同一条连接上的其它流。
			_ = m.writeFrame(frameClose, id, nil)
			return true
		}
		m.streams[id] = st
		m.mu.Unlock()
		select {
		case m.accept <- st:
		default:
			// 待接受队列已满：拒绝新子流而不是关闭整条复用连接。
			m.removeStream(id)
			st.abort()
			_ = m.writeFrame(frameClose, id, nil)
			return true
		}
		if len(payload) > 0 && !st.push(payload) {
			m.removeStream(id)
			st.abort()
			_ = m.writeFrame(frameClose, id, nil)
		}
	case frameData:
		if st := m.stream(id); st != nil {
			if !st.push(payload) {
				// 单流缓冲超限：中止该子流并通知对端，避免整条复用连接被关闭。
				m.removeStream(id)
				st.abort()
				_ = m.writeFrame(frameClose, id, nil)
			}
		}
	case frameClose:
		if st := m.stream(id); st != nil {
			st.remoteClose()
		}
	case frameWindow:
		if len(payload) != 4 {
			return false
		}
		if st := m.stream(id); st != nil {
			st.setWindow(int(binary.BigEndian.Uint32(payload)))
		}
	case frameDgram:
		d := Datagram{ID: id, Payload: payload}
		select {
		case m.dgram <- d:
		default:
			// 实时数据报队列满时丢弃最旧的
			select {
			case <-m.dgram:
			default:
			}
			select {
			case m.dgram <- d:
			default:
			}
		}
	case framePing:
		_ = m.writeFrame(framePong, id, nil)
	case framePong:
		// 保活响应无需处理
	default:
		return false
	}
	return true
}

// Open 打开一条新子流。
func (m *Conn) Open() (*Stream, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrClosed
	}
	if len(m.streams) >= maxStreams {
		m.mu.Unlock()
		return nil, errTooMany
	}
	id := m.nextID
	m.nextID += 2
	st := newStream(m, id)
	m.streams[id] = st
	m.mu.Unlock()
	if err := m.writeFrame(frameOpen, id, nil); err != nil {
		m.removeStream(id)
		return nil, err
	}
	return st, nil
}

// Accept 接受对端打开的子流。
func (m *Conn) Accept() (*Stream, error) {
	select {
	case st := <-m.accept:
		return st, nil
	case <-m.done:
		return nil, ErrClosed
	}
}

// SendDatagram 在复用连接上发送一个不可靠数据报。
func (m *Conn) SendDatagram(id uint32, p []byte) error {
	if len(p) > maxFramePayload {
		return errFrame
	}
	return m.writeFrame(frameDgram, id, p)
}

// RecvDatagram 读取一个数据报。
func (m *Conn) RecvDatagram(timeout time.Duration) (Datagram, error) {
	var timer <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	select {
	case d := <-m.dgram:
		return d, nil
	case <-timer:
		return Datagram{}, ErrStreamClosed
	case <-m.done:
		return Datagram{}, ErrClosed
	}
}

func (m *Conn) removeStream(id uint32) {
	m.mu.Lock()
	delete(m.streams, id)
	m.mu.Unlock()
}

// Close 关闭复用连接及底层连接。
func (m *Conn) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		close(m.done)
		_ = m.c.Close()
	})
	return nil
}

// Stream 是一条子流，实现 net.Conn（地址为占位值）。
type Stream struct {
	m  *Conn
	id uint32

	mu       sync.Mutex
	rbuf     []byte
	closed   bool
	wroteEOF bool
	peerDone bool
	sendWin  int
	rdl      time.Time
	wdl      time.Time

	readSig chan struct{}
	winSig  chan struct{}
}

func newStream(m *Conn, id uint32) *Stream {
	return &Stream{
		m:       m,
		id:      id,
		sendWin: initialWindow,
		readSig: make(chan struct{}, 1),
		winSig:  make(chan struct{}, 1),
	}
}

// ID 返回子流编号。
func (s *Stream) ID() uint32 { return s.id }

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *Stream) push(p []byte) bool {
	s.mu.Lock()
	if len(s.rbuf)+len(p) > maxStreamBuf {
		s.mu.Unlock()
		return false
	}
	s.rbuf = append(s.rbuf, p...)
	s.mu.Unlock()
	signal(s.readSig)
	return true
}

func (s *Stream) remoteClose() {
	s.mu.Lock()
	s.peerDone = true
	s.mu.Unlock()
	signal(s.readSig)
}

// setWindow 累加对端授予的发送额度（正数增量）。
// 旧实现把对端"剩余接收缓冲"当作绝对值覆盖 sendWin，未计入在途字节，
// 高吞吐时会多发导致对端 push 超限；改为信用增量后收发双方严格守恒。
func (s *Stream) setWindow(w int) {
	if w <= 0 {
		return
	}
	s.mu.Lock()
	s.sendWin += w
	if s.sendWin > maxStreamBuf {
		s.sendWin = maxStreamBuf
	}
	s.mu.Unlock()
	signal(s.winSig)
}

// abort 在本端中止子流（对端违规/缓冲超限时使用），不关闭整条复用连接。
func (s *Stream) abort() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	signal(s.readSig)
}

// Read 实现 net.Conn。
func (s *Stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		s.mu.Lock()
		if len(s.rbuf) > 0 {
			n := copy(p, s.rbuf)
			s.rbuf = s.rbuf[n:]
			s.mu.Unlock()
			// 按实际消费字节数返还信用，发送端累加后继续发送。
			_ = s.m.writeFrame(frameWindow, s.id, encodeWindow(n))
			return n, nil
		}
		if s.closed {
			s.mu.Unlock()
			return 0, ErrStreamClosed
		}
		if s.peerDone {
			s.mu.Unlock()
			return 0, io.EOF
		}
		dl := s.rdl
		s.mu.Unlock()

		var timer *time.Timer
		var timeout <-chan time.Time
		if !dl.IsZero() {
			d := time.Until(dl)
			if d <= 0 {
				return 0, errDeadline
			}
			timer = time.NewTimer(d)
			timeout = timer.C
		}
		select {
		case <-s.readSig:
		case <-timeout:
			return 0, errDeadline
		case <-s.m.done:
			if timer != nil {
				timer.Stop()
			}
			return 0, ErrClosed
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// Write 实现 net.Conn。
func (s *Stream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		s.mu.Lock()
		if s.closed || s.wroteEOF {
			s.mu.Unlock()
			return written, ErrStreamClosed
		}
		win := s.sendWin
		dl := s.wdl
		s.mu.Unlock()
		if win <= 0 {
			var timer *time.Timer
			var timeout <-chan time.Time
			if !dl.IsZero() {
				d := time.Until(dl)
				if d <= 0 {
					return written, errDeadline
				}
				timer = time.NewTimer(d)
				timeout = timer.C
			}
			select {
			case <-s.winSig:
			case <-timeout:
				return written, errDeadline
			case <-s.m.done:
				if timer != nil {
					timer.Stop()
				}
				return written, ErrClosed
			}
			if timer != nil {
				timer.Stop()
			}
			continue
		}
		n := len(p)
		if n > maxFramePayload {
			n = maxFramePayload
		}
		if n > win {
			n = win
		}
		if err := s.m.writeFrame(frameData, s.id, p[:n]); err != nil {
			return written, err
		}
		s.mu.Lock()
		s.sendWin -= n
		s.mu.Unlock()
		written += n
		p = p[n:]
	}
	return written, nil
}

// CloseWrite 半关闭写方向：对端读到 EOF 后仍可继续回写。
func (s *Stream) CloseWrite() error {
	s.mu.Lock()
	if s.wroteEOF || s.closed {
		s.mu.Unlock()
		return nil
	}
	s.wroteEOF = true
	s.mu.Unlock()
	return s.m.writeFrame(frameClose, s.id, nil)
}

// Close 关闭子流。
func (s *Stream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	signal(s.readSig)
	_ = s.m.writeFrame(frameClose, s.id, nil)
	s.m.removeStream(s.id)
	return nil
}

// Closed 返回本端是否已关闭。
func (s *Stream) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// LocalAddr 返回占位地址。
func (s *Stream) LocalAddr() net.Addr { return addr("mux-local") }

// RemoteAddr 返回占位地址。
func (s *Stream) RemoteAddr() net.Addr { return addr("mux-peer") }

// SetDeadline 设置读写超时。
func (s *Stream) SetDeadline(t time.Time) error {
	s.mu.Lock()
	s.rdl, s.wdl = t, t
	s.mu.Unlock()
	return nil
}

// SetReadDeadline 设置读超时。
func (s *Stream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.rdl = t
	s.mu.Unlock()
	return nil
}

// SetWriteDeadline 设置写超时。
func (s *Stream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.wdl = t
	s.mu.Unlock()
	return nil
}

func encodeWindow(w int) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(w))
	return b[:]
}
