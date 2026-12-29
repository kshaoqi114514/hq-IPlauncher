package proto

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"hqip/internal/aeadchan"
)

const (
	// ReceiptVersion 是当前回执码格式版本。
	ReceiptVersion = 1
	// ReceiptPrefix 是回执码前缀，用于和连接码（HQ1-）区分。
	ReceiptPrefix = "HQ2-"
	// MaxReceiptLen 限制回执码长度，避免内存放大。
	MaxReceiptLen = 2048
	// MaxReceiptCandidates 限制回执码携带的候选地址数量。
	MaxReceiptCandidates = 16
	// ReceiptTTL 是回执码的最长有效期。
	ReceiptTTL = 10 * time.Minute
)

// Receipt 是访问端回传给共享端的打洞回执（HQ2-）：
// 携带访问端在打洞套接字上的公网映射地址与证书指纹，
// 由连接码内一次性 PSK 派生的密钥做 HMAC-SHA256 认证。
type Receipt struct {
	V    int         `json:"v"`
	ID   string      `json:"id"`
	NAT  string      `json:"nat"`
	Cand []Candidate `json:"cand"`
	FP   string      `json:"fp"`
	IAT  int64       `json:"iat"`
	EXP  int64       `json:"exp"`
	MAC  string      `json:"mac,omitempty"`
}

func receiptKey(psk []byte) ([]byte, error) {
	return aeadchan.DeriveKey(psk, nil, "hq-iplauncher/receipt/mac")
}

// macBytes 计算回执码的 HMAC-SHA256（不含 mac 字段本身的规范 JSON）。
func (r *Receipt) macBytes(psk []byte) ([]byte, error) {
	key, err := receiptKey(psk)
	if err != nil {
		return nil, err
	}
	cp := *r
	cp.MAC = ""
	body, err := json.Marshal(&cp)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, key)
	m.Write(body)
	return m.Sum(nil), nil
}

// Encode 校验、签名并编码回执码。
func (r *Receipt) Encode(psk []byte) (string, error) {
	if len(psk) != 32 {
		return "", errors.New("回执码密钥不合法")
	}
	if err := r.Validate(); err != nil {
		return "", err
	}
	mac, err := r.macBytes(psk)
	if err != nil {
		return "", err
	}
	cp := *r
	cp.MAC = base64.RawURLEncoding.EncodeToString(mac)
	b, err := json.Marshal(&cp)
	if err != nil {
		return "", err
	}
	if len(b) > MaxReceiptLen {
		return "", errors.New("回执码内容过长")
	}
	return ReceiptPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeReceipt 解析并验证回执码：字段、有效期之外的 HMAC 必须与连接码 PSK 匹配。
func DecodeReceipt(s string, psk []byte) (*Receipt, error) {
	if len(psk) != 32 {
		return nil, errors.New("回执码密钥不合法")
	}
	s = strings.Join(strings.Fields(s), "")
	if s == "" {
		return nil, errors.New("回执码为空")
	}
	if len(s) > MaxReceiptLen {
		return nil, errors.New("回执码过长")
	}
	if !strings.HasPrefix(strings.ToUpper(s), ReceiptPrefix) {
		return nil, errors.New("回执码格式不正确，应以 " + ReceiptPrefix + " 开头")
	}
	raw, err := base64.RawURLEncoding.DecodeString(s[len(ReceiptPrefix):])
	if err != nil {
		return nil, errors.New("回执码内容损坏，请重新复制")
	}
	if len(raw) > MaxReceiptLen {
		return nil, errors.New("回执码内容过长")
	}
	var r Receipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, errors.New("回执码内容损坏，请重新复制")
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	got, err := base64.RawURLEncoding.DecodeString(r.MAC)
	if err != nil || len(got) != sha256.Size {
		return nil, errors.New("回执码签名不合法")
	}
	want, err := r.macBytes(psk)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return nil, errors.New("回执码认证失败：与当前连接码不匹配")
	}
	return &r, nil
}

// Validate 校验回执码的每一个字段，任何不合规的字段都会被拒绝。
func (r *Receipt) Validate() error {
	if r == nil {
		return errors.New("回执码为空")
	}
	if r.V != ReceiptVersion {
		return fmt.Errorf("不支持的回执码版本 %d", r.V)
	}
	if len(r.ID) != 12 {
		return errors.New("回执码 ID 长度不合法")
	}
	if _, err := base64.RawURLEncoding.DecodeString(r.ID); err != nil {
		return errors.New("回执码 ID 编码不合法")
	}
	switch r.NAT {
	case "NAT1", "NAT2", "NAT3", "NAT4", "none", "unknown":
	default:
		return errors.New("回执码 NAT 类型不合法")
	}
	if len(r.Cand) == 0 {
		return errors.New("回执码缺少候选地址")
	}
	if len(r.Cand) > MaxReceiptCandidates {
		return errors.New("回执码候选地址过多")
	}
	for i := range r.Cand {
		cd := &r.Cand[i]
		if cd.Net != "udp" {
			return errors.New("回执码候选协议不合法")
		}
		switch cd.Kind {
		case "lan", "wan":
		default:
			return errors.New("回执码候选类型不合法")
		}
		if err := ValidAddr(cd.Addr); err != nil {
			return err
		}
	}
	if len(r.FP) != 64 {
		return errors.New("回执码证书指纹不合法")
	}
	if _, err := hex.DecodeString(r.FP); err != nil {
		return errors.New("回执码证书指纹不合法")
	}
	if r.IAT <= 0 || r.EXP <= r.IAT {
		return errors.New("回执码有效期不合法")
	}
	if r.EXP-r.IAT > int64(ReceiptTTL/time.Second) {
		return errors.New("回执码有效期超出限制")
	}
	return nil
}

// CheckFresh 校验回执码是否仍在有效期内。
func (r *Receipt) CheckFresh(now time.Time) error {
	if now.Unix() > r.EXP {
		return errors.New("回执码已过期，请让访问端重新生成")
	}
	if r.IAT-now.Unix() > int64(ClockSkew/time.Second) {
		return errors.New("回执码时间异常，请校准双方系统时间")
	}
	return nil
}

// Fingerprint 返回回执码携带的证书指纹原始字节。
func (r *Receipt) Fingerprint() ([32]byte, error) {
	var out [32]byte
	raw, err := hex.DecodeString(strings.ToLower(r.FP))
	if err != nil || len(raw) != 32 {
		return out, errors.New("回执码证书指纹不合法")
	}
	copy(out[:], raw)
	return out, nil
}
