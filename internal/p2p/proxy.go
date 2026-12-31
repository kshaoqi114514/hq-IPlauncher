package p2p

import (
	"hqip/internal/mux"
	"hqip/internal/netx"
	"net"
	"time"
)

// proxyTCP 把子流与本地 TCP 服务互连。
// 本地服务拨号失败与转发中的非正常错误都会写入日志，便于定位共享端一侧的故障；
// 对端主动断开（EOF/重置）属正常收尾，不刷错误日志。
func proxyTCP(st *mux.Stream, target string, logf func(string, ...any)) {
	defer st.Close()
	conn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		if logf != nil {
			logf("共享端无法连接本机服务 %s：%v", target, err)
		}
		return
	}
	defer conn.Close()
	netx.Pipe(st, conn, "访问端", "本机 "+target, logf)
}

// serveLocalTCP 在访问端把本地 TCP 连接映射为子流。
func serveLocalTCP(ln net.Listener, mc *mux.Conn, logf func(string, ...any)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			st, err := mc.Open()
			if err != nil {
				if logf != nil {
					logf("访问端无法打开到共享端的子流：%v", err)
				}
				return
			}
			netx.Pipe(c, st, "客户端", "共享端", logf)
			_ = st.Close()
		}(c)
	}
}

// serveTunnelTCP 在共享端接受子流并连接本机服务。
func serveTunnelTCP(mc *mux.Conn, target string, enabled bool, logf func(string, ...any)) {
	for {
		st, err := mc.Accept()
		if err != nil {
			return
		}
		if !enabled {
			_ = st.Close()
			continue
		}
		go proxyTCP(st, target, logf)
	}
}
