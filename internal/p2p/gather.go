package p2p

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"time"

	"hqip/internal/config"
	"hqip/internal/nat"
	"hqip/internal/natpmp"
	"hqip/internal/proto"
	"hqip/internal/stun"
	"hqip/internal/upnp"
)

// gathered 是一次共享端准备阶段的全部网络资源。
type gathered struct {
	tcpLn      net.Listener
	tcpPort    int
	udpConn    *net.UDPConn
	udpPort    int
	candidates []proto.Candidate
	report     nat.Report
	cleanup    func()
}

// localIPs 枚举本机可用的局域网 IPv4 与全局 IPv6 地址。
func localIPs() (lan []string, v6 []string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				lan = append(lan, v4.String())
			} else if ip.IsGlobalUnicast() && !isULA(ip) {
				v6 = append(v6, ip.String())
			}
		}
	}
	return lan, v6
}

func isULA(ip net.IP) bool {
	_, ula, err := net.ParseCIDR("fc00::/7")
	return err == nil && ula.Contains(ip)
}

// stunMapped 在指定 UDP 套接字上探测公网映射。
func stunMapped(ctx context.Context, conn *net.UDPConn, servers []string) netip.AddrPort {
	for _, s := range servers {
		res, err := stun.QueryWithSocket(ctx, conn, s, stun.Options{Timeout: 1200 * time.Millisecond})
		if err == nil && res.Mapped.IsValid() {
			return res.Mapped
		}
	}
	return netip.AddrPort{}
}

// portMap 尝试 UPnP 与 NAT-PMP 端口映射，返回公网 IP 与清理函数。
type mapping struct {
	extIP   string
	tcpPort int
	udpPort int
	cleanup func()
}

func tryPortMap(ctx context.Context, tcpPort, udpPort int) *mapping {
	m := &mapping{tcpPort: tcpPort, udpPort: udpPort, cleanup: func() {}}
	var up *upnp.Client
	dctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	up, err := upnp.Discover(dctx, 2500*time.Millisecond)
	cancel()
	if err == nil {
		extIP, ipErr := up.ExternalIP(ctx)
		if ipErr == nil {
			m.extIP = extIP
		}
		okTCP := up.AddMapping(ctx, "tcp", tcpPort, tcpPort, "hq-IPlauncher", 0) == nil
		okUDP := up.AddMapping(ctx, "udp", udpPort, udpPort, "hq-IPlauncher", 0) == nil
		if okTCP || okUDP {
			m.cleanup = func() {
				if okTCP {
					_ = up.DeleteMapping(context.Background(), "tcp", tcpPort)
				}
				if okUDP {
					_ = up.DeleteMapping(context.Background(), "udp", udpPort)
				}
			}
			if !okTCP {
				m.tcpPort = 0
			}
			if !okUDP {
				m.udpPort = 0
			}
			return m
		}
	}
	// NAT-PMP 回退：网关地址取自 UPnP 发现结果。
	gateway := ""
	if up != nil {
		gateway = up.Gateway()
	}
	if gateway == "" {
		return m
	}
	np := natpmp.New(gateway, 1500*time.Millisecond)
	if ip, err := np.ExternalAddr(ctx); err == nil && ip != nil {
		m.extIP = ip.String()
	}
	okTCP, okUDP := false, false
	if p, err := np.Map(ctx, "tcp", tcpPort, tcpPort, time.Hour); err == nil {
		m.tcpPort, okTCP = p, true
	}
	if p, err := np.Map(ctx, "udp", udpPort, udpPort, time.Hour); err == nil {
		m.udpPort, okUDP = p, true
	}
	if okTCP || okUDP {
		m.cleanup = func() {
			// NAT-PMP 映射会自然过期，无需显式删除。
		}
		if !okTCP {
			m.tcpPort = 0
		}
		if !okUDP {
			m.udpPort = 0
		}
	}
	return m
}

// gather 创建监听套接字、探测 NAT 并生成候选地址列表。
func gather(ctx context.Context, stunServers []string) (*gathered, error) {
	g := &gathered{}
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, errors.New("无法创建 TCP 监听端口：" + err.Error())
	}
	g.tcpLn = ln
	g.tcpPort = ln.Addr().(*net.TCPAddr).Port
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		ln.Close()
		return nil, errors.New("无法创建 UDP 打洞端口：" + err.Error())
	}
	g.udpConn = udpConn
	g.udpPort = udpConn.LocalAddr().(*net.UDPAddr).Port

	lan, v6 := localIPs()
	// 三项探测互相独立，并行执行以缩短连接码生成时间。
	pubCh := make(chan netip.AddrPort, 1)
	go func() { pubCh <- stunMapped(ctx, udpConn, stunServers) }()
	mpCh := make(chan *mapping, 1)
	go func() { mpCh <- tryPortMap(ctx, g.tcpPort, g.udpPort) }()
	g.report = nat.Detect(ctx, stunServers, 1200*time.Millisecond)
	pub := <-pubCh
	mp := <-mpCh
	extIP := mp.extIP
	if !pub.IsValid() && extIP != "" {
		if ip, err := netip.ParseAddr(extIP); err == nil {
			pub = netip.AddrPortFrom(ip, uint16(g.udpPort))
		}
	}

	var cands []proto.Candidate
	add := func(network, kind, host string, port int) {
		if port <= 0 {
			return
		}
		addr, err := proto.JoinHostPort(host, port)
		if err != nil {
			return
		}
		for _, c := range cands {
			if c.Net == network && c.Addr == addr {
				return
			}
		}
		cands = append(cands, proto.Candidate{Net: network, Kind: kind, Addr: addr})
	}
	for _, ip := range lan {
		add("tcp", "lan", ip, g.tcpPort)
		add("udp", "lan", ip, g.udpPort)
	}
	for _, ip := range v6 {
		add("tcp", "ipv6", ip, g.tcpPort)
	}
	if pub.IsValid() {
		add("tcp", "wan", pub.Addr().String(), g.tcpPort)
		add("udp", "wan", pub.Addr().String(), int(pub.Port()))
	}
	if mp.tcpPort > 0 && extIP != "" {
		add("tcp", "upnp", extIP, mp.tcpPort)
	}
	if mp.udpPort > 0 && extIP != "" {
		add("udp", "upnp", extIP, mp.udpPort)
	}
	if len(cands) == 0 {
		ln.Close()
		udpConn.Close()
		return nil, errors.New("没有可用的候选地址，请检查网络连接")
	}
	g.candidates = cands
	g.cleanup = func() {
		mp.cleanup()
		_ = ln.Close()
		_ = udpConn.Close()
	}
	return g, nil
}

// localServiceAddr 返回本机服务地址。
func localServiceAddr(host string, port int) string {
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// statusCandidates 把候选地址转成便于展示的字符串列表。
func statusCandidates(list []proto.Candidate) []string {
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.Net+"://"+c.Addr)
	}
	return out
}

// defaultSTUN 返回内置的公共 STUN 列表。
func defaultSTUN() []string { return config.Default().STUN }
