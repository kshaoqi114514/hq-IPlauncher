package config

import "fmt"

// ServerLimits 聚合中转服务端的 9 项运行限制（秒级整型配置）。
// 它既嵌入在 ServerSettings（JSON 中平铺为同名字段），也作为
// /api/relay/limits 的读写载荷，后续新增限制项只需扩展本结构与 Specs。
type ServerLimits struct {
	MaxClients          int `json:"maxClients"`
	MaxPortsPerTunnel   int `json:"maxPortsPerTunnel"`
	MaxVisitorUDP       int `json:"maxVisitorUDP"`
	MaxVisitorTCP       int `json:"maxVisitorTCP"`
	HandshakeTimeoutSec int `json:"handshakeTimeoutSec"`
	VisitorTimeoutSec   int `json:"visitorTimeoutSec"`
	VisitorIdleSec      int `json:"visitorIdleSec"`
	UDPPacketsPerSec    int `json:"udpPacketsPerSec"`
	UDPBurst            int `json:"udpBurst"`
}

// LimitSpec 描述一项运行限制的元数据：键名（与 JSON 字段一致）、默认值、
// 合法区间与中文名称/单位，用于接口发现、校验与后续设置界面自动生成表单。
type LimitSpec struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Unit    string `json:"unit,omitempty"`
	Default int    `json:"default"`
	Min     int    `json:"min"`
	Max     int    `json:"max"`
}

// serverLimitSpecs 是运行限制的元数据表，顺序即接口返回顺序。
// 默认值与 config.go 中的 Default* 常量保持一致（由测试校验）。
var serverLimitSpecs = []LimitSpec{
	{Key: "maxClients", Label: "最大在线客户端数", Default: DefaultMaxClients, Min: 1, Max: 1024},
	{Key: "maxPortsPerTunnel", Label: "单隧道最大端口数", Default: DefaultMaxPortsPerTunnel, Min: 1, Max: 1024},
	{Key: "maxVisitorUDP", Label: "每外网端口 UDP 访客映射上限", Default: DefaultMaxVisitorUDP, Min: 1, Max: 65536},
	{Key: "maxVisitorTCP", Label: "访客 TCP 并发上限", Default: DefaultMaxVisitorTCP, Min: 1, Max: 65536},
	{Key: "handshakeTimeoutSec", Label: "握手超时", Unit: "秒", Default: DefaultHandshakeTimeoutSec, Min: 1, Max: 120},
	{Key: "visitorTimeoutSec", Label: "等待客户端建立数据通道超时", Unit: "秒", Default: DefaultVisitorTimeoutSec, Min: 1, Max: 300},
	{Key: "visitorIdleSec", Label: "访客空闲连接回收时间", Unit: "秒", Default: DefaultVisitorIdleSec, Min: 10, Max: 86400},
	{Key: "udpPacketsPerSec", Label: "单会话 UDP 入站限速", Unit: "包/秒", Default: DefaultUDPPacketsPerSec, Min: 1, Max: 1000000},
	{Key: "udpBurst", Label: "单会话 UDP 突发额度", Unit: "包", Default: DefaultUDPBurst, Min: 1, Max: 1000000},
}

// ServerLimitSpecs 返回运行限制元数据表的副本（调用方可自由修改）。
func ServerLimitSpecs() []LimitSpec {
	out := make([]LimitSpec, len(serverLimitSpecs))
	copy(out, serverLimitSpecs)
	return out
}

// DefaultServerLimits 返回内置默认运行限制。
func DefaultServerLimits() ServerLimits {
	return ServerLimits{
		MaxClients:          DefaultMaxClients,
		MaxPortsPerTunnel:   DefaultMaxPortsPerTunnel,
		MaxVisitorUDP:       DefaultMaxVisitorUDP,
		MaxVisitorTCP:       DefaultMaxVisitorTCP,
		HandshakeTimeoutSec: DefaultHandshakeTimeoutSec,
		VisitorTimeoutSec:   DefaultVisitorTimeoutSec,
		VisitorIdleSec:      DefaultVisitorIdleSec,
		UDPPacketsPerSec:    DefaultUDPPacketsPerSec,
		UDPBurst:            DefaultUDPBurst,
	}
}

// get 按 spec.Key 读取字段值。
func (l ServerLimits) get(key string) (int, bool) {
	switch key {
	case "maxClients":
		return l.MaxClients, true
	case "maxPortsPerTunnel":
		return l.MaxPortsPerTunnel, true
	case "maxVisitorUDP":
		return l.MaxVisitorUDP, true
	case "maxVisitorTCP":
		return l.MaxVisitorTCP, true
	case "handshakeTimeoutSec":
		return l.HandshakeTimeoutSec, true
	case "visitorTimeoutSec":
		return l.VisitorTimeoutSec, true
	case "visitorIdleSec":
		return l.VisitorIdleSec, true
	case "udpPacketsPerSec":
		return l.UDPPacketsPerSec, true
	case "udpBurst":
		return l.UDPBurst, true
	}
	return 0, false
}

// set 按 spec.Key 写入字段值。
func (l *ServerLimits) set(key string, v int) bool {
	switch key {
	case "maxClients":
		l.MaxClients = v
	case "maxPortsPerTunnel":
		l.MaxPortsPerTunnel = v
	case "maxVisitorUDP":
		l.MaxVisitorUDP = v
	case "maxVisitorTCP":
		l.MaxVisitorTCP = v
	case "handshakeTimeoutSec":
		l.HandshakeTimeoutSec = v
	case "visitorTimeoutSec":
		l.VisitorTimeoutSec = v
	case "visitorIdleSec":
		l.VisitorIdleSec = v
	case "udpPacketsPerSec":
		l.UDPPacketsPerSec = v
	case "udpBurst":
		l.UDPBurst = v
	default:
		return false
	}
	return true
}

// Keys 返回全部运行限制键名（按元数据表顺序）。
func ServerLimitKeys() []string {
	keys := make([]string, 0, len(serverLimitSpecs))
	for _, sp := range serverLimitSpecs {
		keys = append(keys, sp.Key)
	}
	return keys
}

// Values 把运行限制转为 键名→值 映射，便于后续通用设置/对比逻辑复用。
func (l ServerLimits) Values() map[string]int {
	out := make(map[string]int, len(serverLimitSpecs))
	for _, sp := range serverLimitSpecs {
		if v, ok := l.get(sp.Key); ok {
			out[sp.Key] = v
		}
	}
	return out
}

// Normalize 返回归一化副本：0/负值回落默认值，越界值收敛到安全区间。
// 用于加载配置时的宽容纠错；接口写入校验使用严格的 Validate。
func (l ServerLimits) Normalize() ServerLimits {
	for _, sp := range serverLimitSpecs {
		if v, ok := l.get(sp.Key); ok {
			l.set(sp.Key, clampRange(v, sp.Default, sp.Min, sp.Max))
		}
	}
	return l
}

// Validate 严格校验每一项是否落在合法区间内，返回首个越界项的可读错误。
func (l ServerLimits) Validate() error {
	for _, sp := range serverLimitSpecs {
		v, ok := l.get(sp.Key)
		if !ok {
			continue
		}
		if v < sp.Min || v > sp.Max {
			return fmt.Errorf("%s（%s）必须在 %d-%d 之间", sp.Label, sp.Key, sp.Min, sp.Max)
		}
	}
	return nil
}

// SetLimit 按 key 设置单个限制字段；key 不存在返回 false（不做范围校验）。
func (l *ServerLimits) SetLimit(key string, v int) bool {
	return l.set(key, v)
}

// GetLimit 按 key 读取单个限制字段；key 不存在返回 false。
func (l ServerLimits) GetLimit(key string) (int, bool) {
	return l.get(key)
}
