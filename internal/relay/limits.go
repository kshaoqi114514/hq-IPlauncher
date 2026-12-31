package relay

import (
	"hqip/internal/config"
	"time"
)

// historyMax 是历史趋势保留的采样点数上限。statsLoop 每 3 秒采样一次，
// 默认保留约 3 分钟（60 点）的连接数/流量历史。
const historyMax = 60

// 历史采样的对外元数据（供 /api/relay/history 与界面展示）。
const (
	// HistoryMax 是历史趋势最多保留的采样点数。
	HistoryMax = historyMax
	// HistoryInterval 是历史采样的时间间隔。
	HistoryInterval = 3 * time.Second
)

// ServerLimits 控制中转服务端运行限制；零值字段自动使用 config 中的默认值，
// 越界值会被收敛到安全区间（见 WithDefaults）。桌面端可在 config.json 的
// server 节点配置，无界面服务端可用命令行参数覆盖。
type ServerLimits struct {
	MaxClients        int
	MaxPortsPerTunnel int
	MaxVisitorUDP     int
	MaxVisitorTCP     int
	HandshakeTimeout  time.Duration
	VisitorTimeout    time.Duration
	VisitorIdle       time.Duration
	UDPPacketsPerSec  int
	UDPBurst          int
}

func clampLimit(v, def, lo, hi int) int {
	if v <= 0 {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// WithDefaults 返回补齐默认值并收敛到合法范围的限制副本。
func (l ServerLimits) WithDefaults() ServerLimits {
	return ServerLimits{
		MaxClients:        clampLimit(l.MaxClients, config.DefaultMaxClients, 1, 1024),
		MaxPortsPerTunnel: clampLimit(l.MaxPortsPerTunnel, config.DefaultMaxPortsPerTunnel, 1, 1024),
		MaxVisitorUDP:     clampLimit(l.MaxVisitorUDP, config.DefaultMaxVisitorUDP, 1, 65536),
		MaxVisitorTCP:     clampLimit(l.MaxVisitorTCP, config.DefaultMaxVisitorTCP, 1, 65536),
		HandshakeTimeout:  clampDuration(l.HandshakeTimeout, time.Duration(config.DefaultHandshakeTimeoutSec)*time.Second, time.Second, 2*time.Minute),
		VisitorTimeout:    clampDuration(l.VisitorTimeout, time.Duration(config.DefaultVisitorTimeoutSec)*time.Second, time.Second, 5*time.Minute),
		VisitorIdle:       clampDuration(l.VisitorIdle, time.Duration(config.DefaultVisitorIdleSec)*time.Second, 10*time.Second, 24*time.Hour),
		UDPPacketsPerSec:  clampLimit(l.UDPPacketsPerSec, config.DefaultUDPPacketsPerSec, 1, 1000000),
		UDPBurst:          clampLimit(l.UDPBurst, config.DefaultUDPBurst, 1, 1000000),
	}
}

// LimitsFromConfig 把配置中的秒级运行限制转换为服务端运行时限制。
func LimitsFromConfig(l config.ServerLimits) ServerLimits {
	return ServerLimits{
		MaxClients:        l.MaxClients,
		MaxPortsPerTunnel: l.MaxPortsPerTunnel,
		MaxVisitorUDP:     l.MaxVisitorUDP,
		MaxVisitorTCP:     l.MaxVisitorTCP,
		HandshakeTimeout:  time.Duration(l.HandshakeTimeoutSec) * time.Second,
		VisitorTimeout:    time.Duration(l.VisitorTimeoutSec) * time.Second,
		VisitorIdle:       time.Duration(l.VisitorIdleSec) * time.Second,
		UDPPacketsPerSec:  l.UDPPacketsPerSec,
		UDPBurst:          l.UDPBurst,
	}
}

// ToConfig 把运行时限制还原为配置结构（秒级整型），供接口展示当前生效值。
func (l ServerLimits) ToConfig() config.ServerLimits {
	return config.ServerLimits{
		MaxClients:          l.MaxClients,
		MaxPortsPerTunnel:   l.MaxPortsPerTunnel,
		MaxVisitorUDP:       l.MaxVisitorUDP,
		MaxVisitorTCP:       l.MaxVisitorTCP,
		HandshakeTimeoutSec: int(l.HandshakeTimeout / time.Second),
		VisitorTimeoutSec:   int(l.VisitorTimeout / time.Second),
		VisitorIdleSec:      int(l.VisitorIdle / time.Second),
		UDPPacketsPerSec:    l.UDPPacketsPerSec,
		UDPBurst:            l.UDPBurst,
	}
}

func clampDuration(v, def, lo, hi time.Duration) time.Duration {
	if v <= 0 {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// HistoryPoint 是一次连接数与流量采样，供界面绘制近几分钟趋势。
// BytesIn/BytesOut 为累计值，界面据此做差分计算吞吐速率。
type HistoryPoint struct {
	Time     int64  `json:"time"`
	Conns    int64  `json:"conns"`
	Clients  int    `json:"clients,omitempty"`
	BytesIn  uint64 `json:"bytesIn"`
	BytesOut uint64 `json:"bytesOut"`
}
