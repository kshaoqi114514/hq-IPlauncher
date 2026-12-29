// Package nat 通过 STUN 探测本机 NAT 类型（NAT1 全锥 / NAT2 受限锥 /
// NAT3 端口受限 / NAT4 对称），供 P2P 模式选择打洞策略并向用户如实提示。
package nat

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	"hqip/internal/stun"
)

// Kind 是 NAT 类型。
type Kind string

const (
	// Unknown 表示探测失败。
	Unknown Kind = "unknown"
	// None 表示没有 NAT（直连公网地址）。
	None Kind = "none"
	// NAT1 全锥型：任何外部主机都能向映射端口发包。
	NAT1 Kind = "NAT1"
	// NAT2 受限锥型：仅允许曾通信过的主机。
	NAT2 Kind = "NAT2"
	// NAT3 端口受限型：仅允许曾通信过的主机与端口。
	NAT3 Kind = "NAT3"
	// NAT4 对称型：每个目标地址分配不同映射端口。
	NAT4 Kind = "NAT4"
)

// Label 返回中文描述。
func (k Kind) Label() string {
	switch k {
	case None:
		return "无 NAT（公网直连）"
	case NAT1:
		return "NAT1 全锥型"
	case NAT2:
		return "NAT2 受限锥型"
	case NAT3:
		return "NAT3 端口受限型"
	case NAT4:
		return "NAT4 对称型"
	default:
		return "NAT 类型未知"
	}
}

// Report 是一次 NAT 探测的完整结果。
type Report struct {
	Kind   Kind
	Public netip.AddrPort
	Local  string
	Server string
	Reason string
	// Guess 表示类型为推断值（服务器不支持 CHANGE-REQUEST 时）。
	Guess bool
}

// DirectPossible 表示该类型是否可能完成 UDP 打洞。
func (r Report) DirectPossible() bool {
	return r.Kind == None || r.Kind == NAT1 || r.Kind == NAT2 || r.Kind == NAT3
}

func publicIP(servers []string) (netip.Addr, bool) {
	for _, s := range servers {
		host := s
		if h, _, err := net.SplitHostPort(s); err == nil {
			host = h
		}
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr, true
		}
		ips, err := net.LookupIP(host)
		if err != nil || len(ips) == 0 {
			continue
		}
		if a, ok := netip.AddrFromSlice(ips[0]); ok {
			return a.Unmap(), true
		}
	}
	return netip.Addr{}, false
}

// serverEndpoint 解析 STUN 服务器的真实地址，用于校验 CHANGE-REQUEST 是否生效。
func serverEndpoint(server string) netip.AddrPort {
	ua, err := net.ResolveUDPAddr("udp", server)
	if err != nil || ua == nil || ua.IP == nil {
		return netip.AddrPort{}
	}
	ip, ok := netip.AddrFromSlice(ua.IP)
	if !ok {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ip.Unmap(), uint16(ua.Port))
}

// Detect 依次执行 RFC 3489 风格测试并给出 NAT 类型。
func Detect(ctx context.Context, servers []string, timeout time.Duration) Report {
	rep := Report{Kind: Unknown}
	if len(servers) == 0 {
		rep.Reason = "未配置 STUN 服务器"
		return rep
	}
	laddr, err := net.ResolveUDPAddr("udp4", "0.0.0.0:0")
	if err != nil {
		rep.Reason = "无法创建探测套接字"
		return rep
	}
	conn, err := net.ListenUDP("udp4", laddr)
	if err != nil {
		rep.Reason = "无法监听本地 UDP 端口"
		return rep
	}
	defer conn.Close()
	if la, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		rep.Local = la.String()
	}
	opts := stun.Options{Timeout: timeout}
	var first stun.Result
	var firstErr error
	for _, s := range servers {
		res, err := stun.QueryWithSocket(ctx, conn, s, opts)
		if err != nil {
			firstErr = err
			continue
		}
		first = res
		break
	}
	if !first.Mapped.IsValid() {
		rep.Reason = "无法连接任何 STUN 服务器"
		if firstErr != nil {
			rep.Reason += "：" + firstErr.Error()
		}
		return rep
	}
	rep.Public = first.Mapped
	rep.Server = first.Server

	// 本机即公网地址：无 NAT。
	if tip, ok := netip.AddrFromSlice(conn.LocalAddr().(*net.UDPAddr).IP); ok {
		if tip.Unmap() == first.Mapped.Addr().Unmap() {
			rep.Kind = None
			return rep
		}
	}

	// 对称 NAT 检测：向不同服务器查询，比较映射端口是否变化。
	for _, s := range servers {
		if s == first.Server {
			continue
		}
		res, err := stun.QueryWithSocket(ctx, conn, s, opts)
		if err != nil {
			continue
		}
		if res.Mapped.Addr() == first.Mapped.Addr() && res.Mapped.Port() != first.Mapped.Port() {
			rep.Kind = NAT4
			rep.Reason = "不同目标获得不同映射端口，判定为对称 NAT"
			return rep
		}
		if res.Mapped.Addr() != first.Mapped.Addr() {
			rep.Kind = NAT4
			rep.Reason = "不同服务器观察到不同公网地址，判定为对称 NAT"
			return rep
		}
		break
	}

	// Test II：让服务器从另一 IP 与端口回包。
	// 必须校验响应来源真的变了，否则不支持 CHANGE-REQUEST 的服务器
	// 会直接忽略该属性并从原地址回包，导致误判为 NAT1。
	// 逐台尝试（最多 3 台），只要有一台真正切换了源地址即可判定。
	changeTimeout := timeout
	if changeTimeout > 900*time.Millisecond {
		changeTimeout = 900 * time.Millisecond
	}
	ordered := make([]string, 0, 3)
	seen := make(map[string]bool)
	if first.Server != "" {
		ordered = append(ordered, first.Server)
		seen[first.Server] = true
	}
	for _, srv := range servers {
		if len(ordered) >= 3 {
			break
		}
		if !seen[srv] {
			ordered = append(ordered, srv)
			seen[srv] = true
		}
	}
	for _, srv := range ordered {
		srvEP := serverEndpoint(srv)
		if !srvEP.IsValid() {
			continue
		}
		res, err := stun.QueryWithSocket(ctx, conn, srv, stun.Options{Timeout: changeTimeout, ChangeIP: true, ChangePort: true})
		if err == nil && res.From.IsValid() && res.From.Addr() != srvEP.Addr() {
			rep.Kind = NAT1
			rep.Reason = "STUN 服务器从另一地址回包，判定为全锥型"
			return rep
		}
	}
	// Test III：让服务器从另一端口回包。
	for _, srv := range ordered {
		srvEP := serverEndpoint(srv)
		if !srvEP.IsValid() {
			continue
		}
		res, err := stun.QueryWithSocket(ctx, conn, srv, stun.Options{Timeout: changeTimeout, ChangePort: true})
		if err == nil && res.From.IsValid() && res.From.Addr() == srvEP.Addr() && res.From.Port() != srvEP.Port() {
			rep.Kind = NAT2
			rep.Reason = "STUN 服务器从另一端口回包，判定为受限锥型"
			return rep
		}
	}
	// 多数服务器不支持 CHANGE-REQUEST，回退为最常见的端口受限型。
	rep.Kind = NAT3
	rep.Guess = true
	rep.Reason = "STUN 服务器未返回切换地址的响应，按端口受限型推断"
	return rep
}

// Describe 生成给用户看的一句话说明。
func (r Report) Describe() string {
	if r.Kind == Unknown {
		return "NAT 类型未知：" + r.Reason
	}
	s := r.Kind.Label()
	if r.Public.IsValid() {
		s += "，公网映射 " + r.Public.String()
	}
	if r.Guess {
		s += "（推断）"
	}
	return s
}

// IsSymmetric 判断是否对称 NAT。
func (r Report) IsSymmetric() bool { return r.Kind == NAT4 }

// ParseKind 将字符串转回 Kind，用于连接码解析。
func ParseKind(s string) Kind {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "NAT1":
		return NAT1
	case "NAT2":
		return NAT2
	case "NAT3":
		return NAT3
	case "NAT4":
		return NAT4
	case "NONE":
		return None
	default:
		return Unknown
	}
}

// ErrNoSTUN 表示没有可用的 STUN 服务器。
var ErrNoSTUN = errors.New("没有可用的 STUN 服务器")
