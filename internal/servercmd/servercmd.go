// Package servercmd 实现无界面公网中转服务端的命令行启动逻辑。
package servercmd

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hqip/internal/config"
	"hqip/internal/logx"
	"hqip/internal/proto"
	"hqip/internal/relay"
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
	if err := fs.Parse(args); err != nil {
		return err
	}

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

	cfg.Server.ListenHost = strings.TrimSpace(*listen)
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
	if cfg.Server.ControlPort < 100 || cfg.Server.DataPort < 100 {
		return errors.New("控制端口与数据端口必须在 100-65535 之间")
	}
	if cfg.Server.PortStart < 100 || cfg.Server.PortEnd > 65535 || cfg.Server.PortStart > cfg.Server.PortEnd {
		return errors.New("隧道端口范围必须在 100-65535 之间")
	}
	if cfg.Server.DataPort == cfg.Server.ControlPort {
		return errors.New("数据端口不能与控制端口相同")
	}

	hash, salt, shown, err := tokenMaterial(cfg, strings.TrimSpace(*token))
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
	if shown != "" {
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

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil
	}
	return b
}

func randomToken(n int) string {
	b := randomBytes(n)
	if b == nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hmacSHA(salt []byte, text string) []byte {
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(text))
	return mac.Sum(nil)
}

// tokenMaterial 优先使用已有哈希，其次使用传入令牌，最后自动生成。
func tokenMaterial(cfg *config.Config, plain string) (hash, salt []byte, shown string, err error) {
	if plain != "" {
		if len(plain) < 8 {
			return nil, nil, "", errors.New("访问令牌至少需要 8 个字符")
		}
		salt = randomBytes(32)
		if salt == nil {
			return nil, nil, "", errors.New("随机数生成失败")
		}
		hash = hmacSHA(salt, plain)
		cfg.Server.TokenHash = base64.RawURLEncoding.EncodeToString(hash)
		cfg.Server.TokenSalt = base64.RawURLEncoding.EncodeToString(salt)
		return hash, salt, "", nil
	}
	if cfg.Server.TokenHash != "" && cfg.Server.TokenSalt != "" {
		h, e1 := base64.RawURLEncoding.DecodeString(cfg.Server.TokenHash)
		s, e2 := base64.RawURLEncoding.DecodeString(cfg.Server.TokenSalt)
		if e1 == nil && e2 == nil && len(h) == 32 && len(s) == 32 {
			return h, s, "", nil
		}
	}
	plain = randomToken(32)
	salt = randomBytes(32)
	if plain == "" || salt == nil {
		return nil, nil, "", errors.New("随机数生成失败")
	}
	hash = hmacSHA(salt, plain)
	cfg.Server.TokenHash = base64.RawURLEncoding.EncodeToString(hash)
	cfg.Server.TokenSalt = base64.RawURLEncoding.EncodeToString(salt)
	return hash, salt, plain, nil
}

// FormatAddr 便于其它包复用地址格式化。
func FormatAddr(host string, port int) string {
	return host + ":" + strconv.Itoa(port)
}
