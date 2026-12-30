// Package frag 在受限的不可靠数据报通道之上提供逻辑数据报分片与重组。
//
// 背景：P2P 与中转模式的 UDP 转发都要经过 AEAD 通道，而单个加密数据报的
// 明文上限只有 1300 字节（受 UDP MTU 约束）。超过该上限的业务 UDP 报文
// （Minecraft Bedrock、QUIC、大 DNS 响应等）若直接发送会失败或被静默丢弃。
// 本包把一条逻辑数据报切分为若干分片逐条交给底层通道发送，接收端按消息 ID
// 重组；小于单包上限的数据报只加 1 字节类型头，保持原有一包一报文的语义。
package frag

import (
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MaxPayload 是单条逻辑数据报允许的最大字节数。
	// 取值略大于 UDP 载荷上限（65507），为上层自带的 4/8 字节会话/访客头留出余量。
	MaxPayload = 65536
	// maxFragments 限制单条消息的分片数量，防止对端构造极端分片消耗内存。
	maxFragments = 64
	// assembleTTL 是未完成分片组的最长保留时间，超时后丢弃并等待对端重传。
	assembleTTL = 3 * time.Second
	// maxAssemblies 是同时存在的未完成分片组上限。
	maxAssemblies = 128

	typeWhole    byte = 0
	typeFragment byte = 1
	// fragmentHeaderLen = 类型(1) + 消息ID(4) + 分片序号(2) + 分片总数(2)
	fragmentHeaderLen = 9
)

var (
	// ErrTooLarge 表示逻辑数据报超过 MaxPayload 或分片数超过上限。
	ErrTooLarge = errors.New("数据报超过分片上限")
)

// Transport 是底层不可靠数据报通道的收发接口。
// Recv 在超时后应返回底层约定的超时错误（原样透传给调用方）。
type Transport interface {
	Send(p []byte) error
	Recv(timeout time.Duration) ([]byte, error)
}

type assembly struct {
	total   int
	parts   [][]byte
	got     int
	size    int
	started time.Time
}

// Chan 在 Transport 上提供逻辑数据报的分片发送与重组接收。
// Send 可被多个协程并发调用；Recv 设计为单读者（与底层通道一致）。
type Chan struct {
	t    Transport
	unit int
	seq  atomic.Uint32

	mu  sync.Mutex
	asm map[uint32]*assembly
}

// New 在底层通道 t 上创建分片通道，unit 是底层单次 Send 允许的最大字节数。
func New(t Transport, unit int) *Chan {
	if unit <= fragmentHeaderLen+1 {
		unit = 1300
	}
	if unit > 1+MaxPayload {
		unit = 1 + MaxPayload
	}
	return &Chan{t: t, unit: unit, asm: make(map[uint32]*assembly)}
}

// Send 发送一条逻辑数据报：能单包放下时只加 1 字节类型头，否则分片发送。
func (c *Chan) Send(p []byte) error {
	if len(p) > MaxPayload {
		return ErrTooLarge
	}
	if len(p) <= c.unit-1 {
		buf := make([]byte, 1+len(p))
		buf[0] = typeWhole
		copy(buf[1:], p)
		return c.t.Send(buf)
	}

	chunk := c.unit - fragmentHeaderLen
	total := (len(p) + chunk - 1) / chunk
	if total > maxFragments {
		return ErrTooLarge
	}
	id := c.seq.Add(1)
	var hdr [fragmentHeaderLen]byte
	hdr[0] = typeFragment
	binary.BigEndian.PutUint32(hdr[1:5], id)
	for i := 0; i < total; i++ {
		start := i * chunk
		end := start + chunk
		if end > len(p) {
			end = len(p)
		}
		buf := make([]byte, fragmentHeaderLen+(end-start))
		copy(buf, hdr[:])
		binary.BigEndian.PutUint16(buf[5:7], uint16(i))
		binary.BigEndian.PutUint16(buf[7:9], uint16(total))
		copy(buf[fragmentHeaderLen:], p[start:end])
		// 单个分片发送失败立即返回；调用方（不可靠数据报）自行决定是否重发整条消息。
		if err := c.t.Send(buf); err != nil {
			return err
		}
	}
	return nil
}

// Recv 等待并返回一条完整的逻辑数据报；超时返回底层 Transport 的错误。
func (c *Chan) Recv(timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining < 0 {
			remaining = 0
		}
		pkt, err := c.t.Recv(remaining)
		if err != nil {
			c.prune()
			return nil, err
		}
		if len(pkt) < 1 {
			continue
		}
		switch pkt[0] {
		case typeWhole:
			out := make([]byte, len(pkt)-1)
			copy(out, pkt[1:])
			return out, nil
		case typeFragment:
			if out, ok := c.acceptFragment(pkt); ok {
				return out, nil
			}
		default:
			// 未知类型（或旧版本对端）直接忽略
		}
	}
}

func (c *Chan) acceptFragment(pkt []byte) ([]byte, bool) {
	if len(pkt) <= fragmentHeaderLen {
		return nil, false
	}
	id := binary.BigEndian.Uint32(pkt[1:5])
	idx := int(binary.BigEndian.Uint16(pkt[5:7]))
	total := int(binary.BigEndian.Uint16(pkt[7:9]))
	if total < 2 || total > maxFragments || idx >= total {
		return nil, false
	}
	chunk := pkt[fragmentHeaderLen:]

	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	a := c.asm[id]
	if a == nil {
		if len(c.asm) >= maxAssemblies {
			return nil, false
		}
		a = &assembly{total: total, parts: make([][]byte, total), started: time.Now()}
		c.asm[id] = a
	}
	if a.total != total {
		delete(c.asm, id)
		return nil, false
	}
	if a.parts[idx] != nil {
		return nil, false // 重复分片，忽略即可
	}
	if a.size+len(chunk) > MaxPayload {
		delete(c.asm, id)
		return nil, false
	}
	part := make([]byte, len(chunk))
	copy(part, chunk)
	a.parts[idx] = part
	a.got++
	a.size += len(chunk)
	if a.got != a.total {
		return nil, false
	}
	out := make([]byte, 0, a.size)
	for _, p := range a.parts {
		out = append(out, p...)
	}
	delete(c.asm, id)
	return out, true
}

func (c *Chan) prune() {
	c.mu.Lock()
	c.pruneLocked()
	c.mu.Unlock()
}

func (c *Chan) pruneLocked() {
	now := time.Now()
	for id, a := range c.asm {
		if now.Sub(a.started) > assembleTTL {
			delete(c.asm, id)
		}
	}
}
