package relay

import (
	"testing"

	"hqip/internal/netx"
)

// TestConnLimitSeparatesDataPort 验证数据端口的建连限额与控制端口分开：
// 控制端口保持 40/s（防扫描），数据端口必须能承受大并发访客转发。
func TestConnLimitSeparatesDataPort(t *testing.T) {
	s := &Server{
		limits:     make(map[string]*netx.RateLimiter),
		dataLimits: make(map[string]*netx.RateLimiter),
	}
	blocked := false
	for i := 0; i < 200; i++ {
		if !s.allowConn("203.0.113.9:40000") {
			blocked = true
			break
		}
	}
	if !blocked {
		t.Fatal("控制端口 40/s 的防扫描限额应当生效")
	}
	// 数据端口：单 IP 连续 200 次建连（模拟 3 隧道 × 12 并发 × 多轮）必须全部放行
	for i := 0; i < 200; i++ {
		if !s.allowDataConn("203.0.113.9:40000") {
			t.Fatalf("数据通道限额过严：第 %d 次建连被拒", i+1)
		}
	}
}

// TestDataConnLimitStillGuardsFlood 数据端口限额仍然要能挡住异常洪泛。
func TestDataConnLimitStillGuardsFlood(t *testing.T) {
	s := &Server{
		limits:     make(map[string]*netx.RateLimiter),
		dataLimits: make(map[string]*netx.RateLimiter),
	}
	blocked := false
	for i := 0; i < 5000; i++ {
		if !s.allowDataConn("203.0.113.10:40000") {
			blocked = true
			break
		}
	}
	if !blocked {
		t.Fatal("数据端口洪泛应被宽松限额挡住")
	}
}
