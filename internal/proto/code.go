package proto

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// CodeVersion 是当前连接码格式版本。
	CodeVersion = 1
	// CodePrefix 前缀便于用户识别连接码，也用于快速拒绝无关文本。
	CodePrefix = "HQ1-"
	// MaxCodeLen 限制连接码长度，避免内存放大。
	MaxCodeLen = 8192
	// MaxCandidates 限制候选地址数量。
	MaxCandidates = 32
	// CodeTTL 是连接码的有效期。
	CodeTTL = 10 * time.Minute
	// ClockSkew 是双端时钟允许的偏差。
	ClockSkew = 90 * time.Second
)

// Candidate 描述一个可供对端尝试连接的候选地址。
type Candidate struct {
	Net  string `json:"n"` // tcp / udp
	Kind string `json:"k"` // lan / wan / ipv6 / upnp / pred
	Addr string `json:"a"` // host:port
}

// Code 是连接码的明文结构，整体经 Base64URL 编码后交给用户传递。
type Code struct {
	V     int         `json:"v"`
	ID    string      `json:"id"`
	Proto string      `json:"proto"`
	Port  int         `json:"port"`
	NAT   string      `json:"nat"`
	Cand  []Candidate `json:"cand"`
	PSK   string      `json:"psk"`
	FP    string      `json:"fp"`
	Name  string      `json:"name,omitempty"`
	IAT   int64       `json:"iat"`
	EXP   int64       `json:"exp"`
}

// Encode 校验并编码连接码。
func (c *Code) Encode() (string, error) {
	if err := c.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	if len(b) > MaxCodeLen {
		return "", errors.New("连接码内容过长")
	}
	return CodePrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeCode 解析用户粘贴的连接码。会容忍聊天工具插入的空白字符，
// 但严格校验结构、地址、密钥与证书指纹格式。
func DecodeCode(s string) (*Code, error) {
	s = strings.Join(strings.Fields(s), "")
	if s == "" {
		return nil, errors.New("连接码为空")
	}
	if len(s) > MaxCodeLen {
		return nil, errors.New("连接码过长")
	}
	if !strings.HasPrefix(strings.ToUpper(s), CodePrefix) {
		return nil, errors.New("连接码格式不正确，应以 " + CodePrefix + " 开头")
	}
	raw, err := base64.RawURLEncoding.DecodeString(s[len(CodePrefix):])
	if err != nil {
		return nil, errors.New("连接码内容损坏，请重新复制")
	}
	if len(raw) > MaxCodeLen {
		return nil, errors.New("连接码内容过长")
	}
	var c Code
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errors.New("连接码内容损坏，请重新复制")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate 校验连接码的每一个字段，任何不合规的字段都会被拒绝。
func (c *Code) Validate() error {
	if c == nil {
		return errors.New("连接码为空")
	}
	if c.V != CodeVersion {
		return fmt.Errorf("不支持的连接码版本 %d", c.V)
	}
	if len(c.ID) != 12 {
		return errors.New("连接码 ID 长度不合法")
	}
	if _, err := base64.RawURLEncoding.DecodeString(c.ID); err != nil {
		return errors.New("连接码 ID 编码不合法")
	}
	if _, err := NormalizeProto(c.Proto); err != nil {
		return err
	}
	if !ValidPort(c.Port) {
		return errors.New("连接码端口不合法")
	}
	switch c.NAT {
	case "NAT1", "NAT2", "NAT3", "NAT4", "none", "unknown":
	default:
		return errors.New("连接码 NAT 类型不合法")
	}
	if len(c.Cand) == 0 {
		return errors.New("连接码缺少候选地址")
	}
	if len(c.Cand) > MaxCandidates {
		return errors.New("连接码候选地址过多")
	}
	for i := range c.Cand {
		cd := &c.Cand[i]
		if cd.Net != "tcp" && cd.Net != "udp" {
			return errors.New("连接码候选协议不合法")
		}
		switch cd.Kind {
		case "lan", "wan", "ipv6", "upnp", "pred":
		default:
			return errors.New("连接码候选类型不合法")
		}
		if err := ValidAddr(cd.Addr); err != nil {
			return err
		}
	}
	psk, err := base64.RawURLEncoding.DecodeString(c.PSK)
	if err != nil || len(psk) != 32 {
		return errors.New("连接码密钥不合法")
	}
	if len(c.FP) != 64 {
		return errors.New("连接码证书指纹不合法")
	}
	if _, err := hex.DecodeString(c.FP); err != nil {
		return errors.New("连接码证书指纹不合法")
	}
	if c.IAT <= 0 || c.EXP <= c.IAT {
		return errors.New("连接码有效期不合法")
	}
	if c.EXP-c.IAT > int64(CodeTTL/time.Second) {
		return errors.New("连接码有效期超出限制")
	}
	if len(c.Name) > 64 {
		return errors.New("连接码名称过长")
	}
	return nil
}

// CheckFresh 校验连接码是否仍在有效期内。
func (c *Code) CheckFresh(now time.Time) error {
	if now.Unix() > c.EXP {
		return ErrCodeExpired
	}
	if c.IAT-now.Unix() > int64(ClockSkew/time.Second) {
		return errors.New("连接码时间异常，请校准系统时间")
	}
	return nil
}

// PinnedFingerprint 返回证书指纹的原始字节。
func (c *Code) PinnedFingerprint() ([]byte, error) {
	fp, err := hex.DecodeString(strings.ToLower(c.FP))
	if err != nil {
		return nil, errors.New("连接码证书指纹不合法")
	}
	return fp, nil
}

// PinnedPSK 返回一次性预共享密钥。
func (c *Code) PinnedPSK() ([]byte, error) {
	psk, err := base64.RawURLEncoding.DecodeString(c.PSK)
	if err != nil || len(psk) != 32 {
		return nil, errors.New("连接码密钥不合法")
	}
	return psk, nil
}

// CandidateAddrs 按网络类型过滤候选地址。
func (c *Code) CandidateAddrs(network string) []string {
	out := make([]string, 0, len(c.Cand))
	for _, cd := range c.Cand {
		if cd.Net == network {
			out = append(out, cd.Addr)
		}
	}
	return out
}
