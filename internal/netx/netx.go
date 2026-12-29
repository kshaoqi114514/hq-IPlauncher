// Package netx 提供各传输层共用的小工具：数据报端点抽象与令牌桶限速器。
package netx

import (
	"errors"
	"sync"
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
