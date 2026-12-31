// Package config 负责配置目录解析、加载、校验与原子保存。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"hqip/internal/proto"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const (
	// AppName 同时用作配置目录名。
	AppName = "hq-IPlauncher"
	// Version 是程序版本号。
	Version = "1.0.2"
	// FileName 是主配置文件。
	FileName = "config.json"
	// ServerFileName 是服务端配置文件。
	ServerFileName = "server.json"
	// MaxConfigSize 限制配置文件大小，避免恶意文件导致内存问题。
	MaxConfigSize = 1 << 20
)

// 中转服务端运行限制默认值（同时作为 config.json 缺省值与 relay 包的兜底默认）。
const (
	DefaultMaxClients          = 16
	DefaultMaxPortsPerTunnel   = 64
	DefaultMaxVisitorUDP       = 512
	DefaultMaxVisitorTCP       = 512
	DefaultHandshakeTimeoutSec = 10
	DefaultVisitorTimeoutSec   = 12
	DefaultVisitorIdleSec      = 600
	DefaultUDPPacketsPerSec    = 4096
	DefaultUDPBurst            = 1024
)

// Tunnel 描述一条隧道配置。P2P 模式只使用本机端口字段，中转模式使用内网/外网两组端口。
type Tunnel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Proto       string `json:"proto"`
	PortMode    string `json:"portMode"`
	Port        int    `json:"port"`
	PortStart   int    `json:"portStart"`
	PortEnd     int    `json:"portEnd"`
	LocalHost   string `json:"localHost"`
	RemoteStart int    `json:"remoteStart"`
	RemoteEnd   int    `json:"remoteEnd"`
	Enabled     bool   `json:"enabled"`
}

// ServerSettings 是公网中转服务端的配置。访问令牌只保存哈希与盐值。
type ServerSettings struct {
	ListenHost  string `json:"listenHost"`
	PublicIP    string `json:"publicIP"`
	ControlPort int    `json:"controlPort"`
	DataPort    int    `json:"dataPort"`
	PortStart   int    `json:"portStart"`
	PortEnd     int    `json:"portEnd"`
	TokenHash   string `json:"tokenHash,omitempty"`
	TokenSalt   string `json:"tokenSalt,omitempty"`

	// ServerLimits 是运行限制（9 项，见 limits.go）；匿名嵌入使 JSON 字段平铺，
	// 对外保持 config.json 的原有扁平结构。
	ServerLimits
}

// Config 是完整配置。敏感字段（令牌）不写入日志。
type Config struct {
	Version int      `json:"version"`
	Theme   string   `json:"theme"`
	Accent  string   `json:"accent"`
	Mode    string   `json:"mode"`
	P2PRole string   `json:"p2pRole"`
	STUN    []string `json:"stun"`

	ShareHost        string `json:"shareHost"`
	SharePort        int    `json:"sharePort"`
	AccessCode       string `json:"accessCode"`
	AccessListenPort int    `json:"accessListenPort"`

	RelayServer      string `json:"relayServer"`
	RelayControlPort int    `json:"relayControlPort"`
	RelayToken       string `json:"relayToken"`
	RelayServerFP    string `json:"relayServerFP,omitempty"`

	Server  ServerSettings `json:"server"`
	Tunnels []Tunnel       `json:"tunnels"`
}

var (
	saveMu sync.Mutex
	dirMu  sync.Mutex
)

// Dir 返回配置目录：Windows 为 %APPDATA%\hq-IPlauncher，Linux 为 ~/.config/hq-IPlauncher。
func Dir() (string, error) {
	dirMu.Lock()
	defer dirMu.Unlock()
	if runtime.GOOS == "windows" {
		if d := strings.TrimSpace(os.Getenv("APPDATA")); d != "" {
			return filepath.Join(d, AppName), nil
		}
	}
	if d, err := os.UserConfigDir(); err == nil && d != "" {
		return filepath.Join(d, AppName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("无法定位用户配置目录")
	}
	return filepath.Join(home, ".config", AppName), nil
}

// EnsureDir 创建配置目录。
func EnsureDir() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建配置目录失败: %w", err)
	}
	return dir, nil
}

// Path 返回主配置文件路径。
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, FileName), nil
}

// defaultSTUN 是内置公共 STUN 服务器列表，Default 与各模块缺省值统一从这里取副本。
var defaultSTUN = []string{
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302",
	"stun1.l.google.com:19302",
	"stun.miwifi.com:3478",
}

// DefaultSTUN 返回内置公共 STUN 列表的副本，调用方可自由修改而不会污染全局。
func DefaultSTUN() []string { return append([]string(nil), defaultSTUN...) }

// Default 返回带示例隧道的默认配置。
func Default() *Config {
	c := &Config{
		Version:          1,
		Theme:            "dark",
		Accent:           "indigo",
		Mode:             "p2p",
		P2PRole:          "share",
		STUN:             DefaultSTUN(),
		ShareHost:        "127.0.0.1",
		SharePort:        25565,
		AccessListenPort: 25565,
		RelayControlPort: 7000,
		Server: ServerSettings{
			ListenHost:   "0.0.0.0",
			ControlPort:  7000,
			DataPort:     7002,
			PortStart:    25565,
			PortEnd:      25565,
			ServerLimits: DefaultServerLimits(),
		},
		Tunnels: []Tunnel{{
			ID:          "sample-tunnel",
			Name:        "示例隧道",
			Proto:       "both",
			PortMode:    "single",
			Port:        25565,
			PortStart:   25565,
			PortEnd:     25565,
			LocalHost:   "127.0.0.1",
			RemoteStart: 25565,
			RemoteEnd:   25565,
			Enabled:     true,
		}},
	}
	return c
}

// LoadOrCreate 读取主配置，文件不存在时创建默认配置。
func LoadOrCreate() (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	c, err := LoadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		c = Default()
		if err := c.Save(); err != nil {
			return c, err
		}
		return c, nil
	}
	return c, err
}

// LoadFile 从指定路径加载配置并做完整校验。
func LoadFile(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > MaxConfigSize {
		return nil, errors.New("配置文件过大")
	}
	buf := make([]byte, st.Size())
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil, err
	}
	return Parse(buf)
}

// Parse 解析配置 JSON，任何非法字段都会被纠正或拒绝。
func Parse(data []byte) (*Config, error) {
	if len(data) == 0 {
		return nil, errors.New("配置文件为空")
	}
	if len(data) > MaxConfigSize {
		return nil, errors.New("配置文件过大")
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, errors.New("配置文件格式损坏")
	}
	c.normalize()
	return &c, nil
}

// normalize 修正缺省值并丢弃不可用的隧道。
func (c *Config) normalize() {
	if c.Version < 1 {
		c.Version = 1
	}
	switch c.Theme {
	case "dark", "light":
	default:
		c.Theme = "dark"
	}
	switch c.Accent {
	case "indigo", "violet", "cyan", "green", "orange", "red":
	default:
		c.Accent = "indigo"
	}
	switch c.Mode {
	case "p2p", "relay":
	default:
		c.Mode = "p2p"
	}
	if c.P2PRole != "access" {
		c.P2PRole = "share"
	}
	if !proto.ValidHost(c.ShareHost) {
		c.ShareHost = "127.0.0.1"
	}
	if !proto.ValidPort(c.SharePort) {
		c.SharePort = 25565
	}
	if !proto.ValidPort(c.AccessListenPort) {
		c.AccessListenPort = 25565
	}
	if !proto.ValidPort(c.RelayControlPort) {
		c.RelayControlPort = 7000
	}
	if !proto.ValidHost(c.RelayServer) {
		c.RelayServer = ""
	}
	if len(c.RelayServerFP) != 0 && len(c.RelayServerFP) != 64 {
		c.RelayServerFP = ""
	}
	if len(c.STUN) == 0 || len(c.STUN) > 16 {
		c.STUN = Default().STUN
	}
	seen := map[string]bool{}
	stun := c.STUN[:0]
	for _, s := range c.STUN {
		if err := proto.ValidAddr(strings.TrimSpace(s)); err == nil && !seen[s] {
			seen[s] = true
			stun = append(stun, strings.TrimSpace(s))
		}
	}
	c.STUN = stun
	if len(c.STUN) == 0 {
		c.STUN = Default().STUN
	}
	c.Server.normalize()
	if len(c.Tunnels) > proto.MaxTunnels {
		c.Tunnels = c.Tunnels[:proto.MaxTunnels]
	}
	out := c.Tunnels[:0]
	for i := range c.Tunnels {
		t := c.Tunnels[i]
		if err := t.Normalize(); err != nil {
			continue
		}
		out = append(out, t)
	}
	c.Tunnels = out
}

func (s *ServerSettings) normalize() {
	s.ListenHost = strings.TrimSpace(s.ListenHost)
	if s.ListenHost == "" || !proto.ValidHost(s.ListenHost) {
		s.ListenHost = "0.0.0.0"
	}
	if s.ControlPort < 100 || s.ControlPort > 65535 {
		s.ControlPort = 7000
	}
	if s.DataPort < 100 || s.DataPort > 65535 || s.DataPort == s.ControlPort {
		s.DataPort = s.ControlPort + 2
		if s.DataPort > 65535 {
			s.DataPort = 7002
		}
	}
	if s.PortStart < 100 || s.PortStart > 65535 {
		s.PortStart = 25565
	}
	if s.PortEnd < 100 || s.PortEnd > 65535 {
		s.PortEnd = 25565
	}
	if s.PortStart > s.PortEnd {
		s.PortStart, s.PortEnd = s.PortEnd, s.PortStart
	}
	if len(s.PublicIP) > 64 {
		s.PublicIP = ""
	}
	if len(s.TokenHash) > 128 || len(s.TokenSalt) > 128 {
		s.TokenHash, s.TokenSalt = "", ""
	}
	// 运行限制：0/负数回落默认值，其余收敛到安全区间（规则集中在 limits.go）。
	s.ServerLimits = s.ServerLimits.Normalize()
}

// clampRange 将 v 收敛到 [lo, hi]；v <= 0 时返回默认值 def。
func clampRange(v, def, lo, hi int) int {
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

// Normalize 校验并补全隧道字段，返回错误表示该隧道不可用。
func (t *Tunnel) Normalize() error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		t.Name = "未命名隧道"
	}
	if len([]rune(t.Name)) > 48 {
		t.Name = string([]rune(t.Name)[:48])
	}
	p, err := proto.NormalizeProto(t.Proto)
	if err != nil {
		return err
	}
	t.Proto = p
	switch t.PortMode {
	case "single", "range":
	default:
		t.PortMode = "single"
	}
	if t.PortMode == "single" {
		if !proto.ValidPort(t.Port) {
			return errors.New("隧道端口不合法")
		}
		t.PortStart, t.PortEnd = t.Port, t.Port
	} else {
		if err := proto.ValidatePortRange(t.PortStart, t.PortEnd); err != nil {
			return err
		}
		t.Port = t.PortStart
	}
	// 本机地址留空时回填回环地址；填写了非法地址必须明确报错，
	// 不能静默改写成 127.0.0.1（否则用户会把错误地址当成生效配置）。
	t.LocalHost = strings.TrimSpace(t.LocalHost)
	if t.LocalHost == "" {
		t.LocalHost = "127.0.0.1"
	} else if !proto.ValidHost(t.LocalHost) {
		return errors.New("本机地址不合法")
	}
	if t.RemoteStart == 0 {
		t.RemoteStart = t.PortStart
	}
	if t.RemoteEnd == 0 {
		t.RemoteEnd = t.RemoteStart + (t.PortEnd - t.PortStart)
	}
	if err := proto.ValidatePortRange(t.RemoteStart, t.RemoteEnd); err != nil {
		return err
	}
	if t.RemoteEnd-t.RemoteStart != t.PortEnd-t.PortStart {
		return errors.New("外网端口数量必须与内网端口数量一致")
	}
	if t.ID == "" {
		id, err := proto.NewID()
		if err != nil {
			return err
		}
		t.ID = id
	}
	if len(t.ID) > 32 {
		return errors.New("隧道 ID 过长")
	}
	// ID 仅允许安全字符，避免任意文本写入配置与界面（生成器使用 Base64URL 字符集）。
	if !proto.ValidTunnelID(t.ID) {
		return errors.New("隧道 ID 只能包含字母、数字、连字符与下划线")
	}
	return nil
}

// FindTunnel 按 ID 查找隧道索引。
func (c *Config) FindTunnel(id string) int {
	for i := range c.Tunnels {
		if c.Tunnels[i].ID == id {
			return i
		}
	}
	return -1
}

// Save 原子保存主配置（临时文件 + 重命名，权限 0600）。
func (c *Config) Save() error {
	p, err := Path()
	if err != nil {
		return err
	}
	return c.SaveFile(p)
}

// SaveFile 原子保存到指定路径。
func (c *Config) SaveFile(path string) error {
	saveMu.Lock()
	defer saveMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return nil
}
