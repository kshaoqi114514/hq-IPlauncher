// Package servercmd 实现无界面公网中转服务端的命令行启动逻辑。
package servercmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"hqip/internal/authtoken"
	"hqip/internal/config"
	"hqip/internal/logx"
	"hqip/internal/proto"
	"hqip/internal/relay"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Run 解析参数并运行中转服务端，直到收到退出信号。
func Run(args []string) error {
	fs := flag.NewFlagSet("hq-IPlauncher-server", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	listen := fs.String("listen", "0.0.0.0", "监听地址")
	controlPort := fs.Int("control-port", 7000, "控制端口（100-65535）")
	dataPort := fs.Int("data-port", 7002, "数据端口（100-65535）")
	publicIP := fs.String("public-ip", "", "公网 IP（留空自动探测）")
	token := fs.String("token", "", "访问令牌（留空自动生成并仅显示一次）")
	portStart := fs.Int("port-start", 25565, "隧道外网端口范围起始")
	portEnd := fs.Int("port-end", 25565, "隧道外网端口范围结束")
	cfgPath := fs.String("config", "", "配置文件路径（默认 配置目录/server.json）")
	stunList := fs.String("stun", "", "STUN 服务器列表，逗号分隔")
	// 运行限制覆盖项（仅在显式传入时覆盖配置文件中的对应值）。
	maxClients := fs.Int("max-clients", 0, "最大在线客户端数（1-1024，0 表示用配置文件/默认值）")
	maxPorts := fs.Int("max-ports-per-tunnel", 0, "单隧道最大端口数（1-1024，0 表示用配置文件/默认值）")
	maxVisitorUDP := fs.Int("max-visitor-udp", 0, "每外网端口 UDP 访客映射上限（0 表示用配置文件/默认值）")
	maxVisitorTCP := fs.Int("max-visitor-tcp", 0, "访客 TCP 并发上限（0 表示用配置文件/默认值）")
	handshakeTimeout := fs.Duration("handshake-timeout", 0, "握手超时时间（如 10s，0 表示用配置文件/默认值）")
	visitorTimeout := fs.Duration("visitor-timeout", 0, "等待客户端建立数据通道超时（如 12s）")
	visitorIdle := fs.Duration("visitor-idle", 0, "访客空闲连接回收时间（如 10m）")
	udpRate := fs.Int("udp-rate", 0, "单会话 UDP 入站限速（包/秒，0 表示用配置文件/默认值）")
	udpBurst := fs.Int("udp-burst", 0, "单会话 UDP 突发额度（0 表示用配置文件/默认值）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	dir, err := config.EnsureDir()
	if err != nil {
		return err
	}
	log := logx.New(dir)
	log.SetEcho(os.Stdout)
	defer log.Close()

	path := strings.TrimSpace(*cfgPath)
	if path == "" {
		path = filepath.Join(dir, config.ServerFileName)
	}
	cfg, err := config.LoadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Default()
	} else if err != nil {
		return errors.New("配置文件解析失败：" + err.Error())
	}

	listenHost := strings.TrimSpace(*listen)
	if listenHost == "" || !proto.ValidHost(listenHost) {
		return errors.New("监听地址不合法")
	}
	if explicit["max-clients"] {
		cfg.Server.MaxClients = *maxClients
	}
	if explicit["max-ports-per-tunnel"] {
		cfg.Server.MaxPortsPerTunnel = *maxPorts
	}
	if explicit["max-visitor-udp"] {
		cfg.Server.MaxVisitorUDP = *maxVisitorUDP
	}
	if explicit["max-visitor-tcp"] {
		cfg.Server.MaxVisitorTCP = *maxVisitorTCP
	}
	if explicit["handshake-timeout"] {
		if *handshakeTimeout < time.Second {
			return errors.New("handshake-timeout 必须不小于 1s")
		}
		cfg.Server.HandshakeTimeoutSec = int(handshakeTimeout.Seconds())
	}
	if explicit["visitor-timeout"] {
		if *visitorTimeout < time.Second {
			return errors.New("visitor-timeout 必须不小于 1s")
		}
		cfg.Server.VisitorTimeoutSec = int(visitorTimeout.Seconds())
	}
	if explicit["visitor-idle"] {
		if *visitorIdle < 10*time.Second {
			return errors.New("visitor-idle 必须不小于 10s")
		}
		cfg.Server.VisitorIdleSec = int(visitorIdle.Seconds())
	}
	if explicit["udp-rate"] {
		cfg.Server.UDPPacketsPerSec = *udpRate
	}
	if explicit["udp-burst"] {
		cfg.Server.UDPBurst = *udpBurst
	}
	cfg.Server.ListenHost = listenHost
	cfg.Server.ControlPort = *controlPort
	cfg.Server.DataPort = *dataPort
	cfg.Server.PortStart = *portStart
	cfg.Server.PortEnd = *portEnd
	if v := strings.TrimSpace(*publicIP); v != "" {
		if !proto.ValidHost(v) {
			return errors.New("公网 IP 格式不合法")
		}
		cfg.Server.PublicIP = v
	}
	if v := strings.TrimSpace(*stunList); v != "" {
		servers := splitList(v)
		if len(servers) == 0 {
			return errors.New("STUN 服务器列表为空")
		}
		for _, s := range servers {
			if err := proto.ValidAddr(s); err != nil {
				return errors.New("STUN 服务器地址不合法：" + s)
			}
		}
		cfg.STUN = servers
	}
	if !proto.ValidPort(cfg.Server.ControlPort) || !proto.ValidPort(cfg.Server.DataPort) ||
		cfg.Server.ControlPort < 100 || cfg.Server.DataPort < 100 {
		return errors.New("控制端口与数据端口必须在 100-65535 之间")
	}
	if !proto.ValidPort(cfg.Server.PortStart) || !proto.ValidPort(cfg.Server.PortEnd) ||
		cfg.Server.PortStart < 100 {
		return errors.New("隧道端口范围必须在 100-65535 之间")
	}
	if cfg.Server.PortStart < 100 || cfg.Server.PortEnd > 65535 || cfg.Server.PortStart > cfg.Server.PortEnd {
		return errors.New("隧道端口范围必须在 100-65535 之间")
	}
	if cfg.Server.DataPort == cfg.Server.ControlPort {
		return errors.New("数据端口不能与控制端口相同")
	}

	hash, salt, shown, err := authtoken.Material(&cfg.Server, strings.TrimSpace(*token))
	if err != nil {
		return err
	}
	cfg.Version = 1
	if err := cfg.SaveFile(path); err != nil {
		return errors.New("保存服务端配置失败：" + err.Error())
	}

	srv, err := relay.NewServer(relay.ServerConfig{
		ListenHost:  cfg.Server.ListenHost,
		ControlPort: cfg.Server.ControlPort,
		DataPort:    cfg.Server.DataPort,
		PublicIP:    cfg.Server.PublicIP,
		TokenHash:   hash,
		TokenSalt:   salt,
		PortStart:   cfg.Server.PortStart,
		PortEnd:     cfg.Server.PortEnd,
		STUN:        cfg.STUN,
		IdentityDir: dir,
		Logger:      log,
		Limits:      relay.LimitsFromConfig(cfg.Server.ServerLimits),
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Run(ctx) }()
	select {
	case <-srv.Ready():
	case err := <-errCh:
		if err == nil {
			err = errors.New("服务端未能启动")
		}
		return err
	case <-time.After(10 * time.Second):
		srv.Close()
		return errors.New("服务端启动超时")
	}

	st := srv.Status()
	fmt.Println("============================================================")
	fmt.Println("  hq-IPlauncher 公网中转服务端 " + config.Version)
	fmt.Println("------------------------------------------------------------")
	fmt.Printf("  控制端口：%d/tcp    数据端口：%d/tcp+udp\n", st.ControlPort, st.DataPort)
	fmt.Printf("  公网地址：%s\n", st.PublicIP)
	fmt.Printf("  隧道端口池：%d-%d\n", st.PortStart, st.PortEnd)
	fmt.Printf("  配置文件：%s\n", path)
	if shown != "" && strings.TrimSpace(*token) == "" {
		fmt.Println("------------------------------------------------------------")
		fmt.Println("  访问令牌（本次自动生成，仅显示一次，请妥善保存）：")
		fmt.Printf("  %s\n", shown)
	}
	fmt.Println("============================================================")
	fmt.Println("  给访问者的地址格式：<公网IP>:<隧道外网端口>")
	fmt.Println("  请确保防火墙放行控制端口、数据端口与隧道端口范围。")
	fmt.Println("============================================================")

	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				cur := srv.Status()
				log.Infof("在线客户端 %d 个，公网地址 %s", len(cur.Clients), cur.PublicIP)
				for _, c := range cur.Clients {
					for _, tn := range c.Tunnels {
						log.Infof("隧道 %s：%s:%d-%d ← 客户端 %s（连接 %d，上行 %d B，下行 %d B）",
							tn.Name, cur.PublicIP, tn.RemoteStart, tn.RemoteEnd, c.Name, tn.Conns, tn.BytesIn, tn.BytesOut)
					}
				}
			}
		}
	}()

	<-ctx.Done()
	srv.Close()
	<-errCh
	log.Infof("中转服务端已停止")
	return nil
}

func splitList(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.Contains(p, ":") {
			p += ":3478"
		}
		out = append(out, p)
	}
	return out
}
