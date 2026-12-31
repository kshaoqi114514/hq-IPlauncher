// Package netx 提供各传输层共用的小工具：数据报端点抽象与令牌桶限速器。
package netx

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
)

// ErrTimeout 表示在截止时间前没有收到数据。
var ErrTimeout = errors.New("读取超时")

// PacketEndpoint 是面向单个对端的数据报端点。
type PacketEndpoint interface {
	// SendPacket 发送一个数据报，实现必须保证并发安全。
	SendPacket(p []byte) error
	// ReadPacket 读取一个数据报，超过截止时间返回 ErrTimeout。
	ReadPacket(buf []byte, deadline time.Time) (int, error)
}

// RateLimiter 是并发安全的令牌桶，用于握手与连接频率限制。
type RateLimiter struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

// NewRateLimiter 创建每秒 perSecond 个事件、突发上限 burst 的限速器。
func NewRateLimiter(perSecond, burst int) *RateLimiter {
	if perSecond < 1 {
		perSecond = 1
	}
	if burst < 1 {
		burst = 1
	}
	return &RateLimiter{
		rate:   float64(perSecond),
		burst:  float64(burst),
		tokens: float64(burst),
		last:   time.Now(),
	}
}

// Allow 消耗一个令牌，返回是否允许通过。
func (r *RateLimiter) Allow() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(r.last).Seconds()
	if elapsed > 0 {
		r.tokens += elapsed * r.rate
		if r.tokens > r.burst {
			r.tokens = r.burst
		}
		r.last = now
	}
	if r.tokens < 1 {
		return false
	}
	r.tokens--
	return true
}

// IsBenignConnErr 判断连接收尾阶段的正常错误：EOF、对端主动关闭、本端关闭、
// 读写超时与连接重置/管道破裂。转发链路据此区分“正常断开”与“真实异常”，
// 避免把每次连接关闭都记成错误日志。
func IsBenignConnErr(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, context.Canceled) || errors.Is(err, os.ErrDeadlineExceeded) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// CloseWrite 在连接支持半关闭时关闭写方向（TCP 与 mux.Stream 支持）。
func CloseWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// Pipe 在 a、b 之间双向转发：a→b 结束后对 b 半关闭，b→a 结束后对 a 半关闭。
// 返回 (a→b 字节数, b→a 字节数)。logf 非空时只记录非正常收尾的转发错误，
// labelA/labelB 用于日志中标识两端方向。
func Pipe(a, b net.Conn, labelA, labelB string, logf func(string, ...any)) (fromA, fromB int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, err := io.Copy(b, a)
		fromA = n
		logCopyErr(logf, labelA+"→"+labelB, err)
		CloseWrite(b)
	}()
	go func() {
		defer wg.Done()
		n, err := io.Copy(a, b)
		fromB = n
		logCopyErr(logf, labelB+"→"+labelA, err)
		CloseWrite(a)
	}()
	wg.Wait()
	return fromA, fromB
}

func logCopyErr(logf func(string, ...any), dir string, err error) {
	if logf == nil || IsBenignConnErr(err) {
		return
	}
	logf("转发异常（%s）：%v", dir, err)
}

// VisitorTable 维护「访客来源地址 ↔ 会话 ID」映射：首次出现的来源分配递增 ID，
// 达到 max 上限时按最近活跃时间淘汰最旧条目。内部自带锁，可并发调用。
type VisitorTable struct {
	mu    sync.Mutex
	max   int
	next  uint32
	bySrc map[string]uint32
	byID  map[uint32]*net.UDPAddr
	last  map[uint32]int64
}

// NewVisitorTable 创建容量为 max 的访客映射表（max <= 0 时取 256）。
func NewVisitorTable(max int) *VisitorTable {
	if max <= 0 {
		max = 256
	}
	return &VisitorTable{
		max:   max,
		bySrc: make(map[string]uint32),
		byID:  make(map[uint32]*net.UDPAddr),
		last:  make(map[uint32]int64),
	}
}

// ID 返回来源地址对应的会话 ID：已有则刷新活跃时间；新来源分配新 ID，
// 满额时先淘汰最久未活跃的条目再分配。
func (t *VisitorTable) ID(src *net.UDPAddr) uint32 {
	key := src.String()
	t.mu.Lock()
	defer t.mu.Unlock()
	if id, ok := t.bySrc[key]; ok {
		t.last[id] = time.Now().UnixNano()
		return id
	}
	if len(t.bySrc) >= t.max {
		var oldestID uint32
		oldestAt := int64(1<<62 - 1)
		for id, at := range t.last {
			if at < oldestAt {
				oldestAt, oldestID = at, id
			}
		}
		if oldestID != 0 {
			if addr := t.byID[oldestID]; addr != nil {
				delete(t.bySrc, addr.String())
			}
			delete(t.byID, oldestID)
			delete(t.last, oldestID)
		}
	}
	t.next++
	id := t.next
	cp := *src
	t.bySrc[key] = id
	t.byID[id] = &cp
	t.last[id] = time.Now().UnixNano()
	return id
}

// Addr 返回会话 ID 对应的访客地址；不存在返回 nil。
func (t *VisitorTable) Addr(id uint32) *net.UDPAddr {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.byID[id]
}

// Len 返回当前映射条目数（来源表与 ID 表同步维护，取来源表长度即可）。
func (t *VisitorTable) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.bySrc)
}
