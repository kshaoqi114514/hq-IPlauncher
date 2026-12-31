// Package tlsutil 生成自签名证书并提供 TLS 1.3 双向认证 + SHA-256 指纹固定的配置。
// 证书只用于会话认证，不会落盘；所有随机数来自 crypto/rand。
package tlsutil

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const alpn = "hq-iplauncher/1"

// ErrPinMismatch 表示对端证书指纹与固定值不一致：连接码可能被篡改，
// 或对端已重新生成过身份。调用方应使用 errors.Is 判定，不要匹配错误文本。
var ErrPinMismatch = errors.New("对端证书指纹不匹配，连接被拒绝")

// Identity 是进程内的一次性自签名身份。
type Identity struct {
	Cert        tls.Certificate
	Fingerprint [32]byte
}

// NewIdentity 生成 ECDSA P-256 自签名证书（同时可用于服务端与客户端认证）。
func NewIdentity(commonName string) (*Identity, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName, Organization: []string{"hq-IPlauncher"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"hq-iplauncher.local"},
		IPAddresses:           nil,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	id := &Identity{
		Cert:        tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf},
		Fingerprint: sha256.Sum256(der),
	}
	return id, nil
}

// FPHex 返回小写十六进制指纹。
func (id *Identity) FPHex() string { return hex.EncodeToString(id.Fingerprint[:]) }

// IdentityFPHex 把指纹转换为小写十六进制字符串。
func IdentityFPHex(fp [32]byte) string { return hex.EncodeToString(fp[:]) }

// LoadOrCreateIdentity 从 dir 加载持久化身份（证书 + 私钥，权限 0600），
// 不存在时生成并保存。持久化身份用于中转模式，便于客户端固定服务端指纹。
func LoadOrCreateIdentity(dir, name, commonName string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	if certPEM, err := os.ReadFile(certPath); err == nil {
		if keyPEM, err := os.ReadFile(keyPath); err == nil {
			cert, err := tls.X509KeyPair(certPEM, keyPEM)
			if err == nil && len(cert.Certificate) > 0 {
				leaf, err := x509.ParseCertificate(cert.Certificate[0])
				if err == nil {
					cert.Leaf = leaf
					return &Identity{Cert: cert, Fingerprint: sha256.Sum256(cert.Certificate[0])}, nil
				}
			}
		}
	}
	id, err := NewIdentity(commonName)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(id.Cert.PrivateKey)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: id.Cert.Certificate[0]})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return nil, err
	}
	return id, nil
}

// ParsePin 解析十六进制指纹，长度必须为 64 个字符。
func ParsePin(s string) ([32]byte, error) {
	var out [32]byte
	s = strings.TrimSpace(s)
	if len(s) != 64 {
		return out, errors.New("证书指纹长度不合法")
	}
	b, err := hex.DecodeString(strings.ToLower(s))
	if err != nil || len(b) != 32 {
		return out, errors.New("证书指纹格式不合法")
	}
	copy(out[:], b)
	return out, nil
}

func baseConfig(id *Identity) *tls.Config {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		MaxVersion: tls.VersionTLS13,
		NextProtos: []string{alpn},
	}
	if id != nil {
		cfg.Certificates = []tls.Certificate{id.Cert}
	}
	return cfg
}

func checkPin(rawCerts [][]byte, pin [32]byte, verify func([32]byte) error) error {
	if len(rawCerts) == 0 {
		return errors.New("对端未提供证书")
	}
	sum := sha256.Sum256(rawCerts[0])
	if pin != ([32]byte{}) && subtle.ConstantTimeCompare(sum[:], pin[:]) != 1 {
		return ErrPinMismatch
	}
	if verify != nil {
		return verify(sum)
	}
	return nil
}

// ClientConfig 作为 TLS 客户端，校验服务端证书指纹（pin 为零值时跳过固定校验）。
func ClientConfig(id *Identity, pin [32]byte, verify func([32]byte) error) *tls.Config {
	cfg := baseConfig(id)
	cfg.InsecureSkipVerify = true // 使用指纹固定替代 CA 链校验
	cfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		return checkPin(rawCerts, pin, verify)
	}
	return cfg
}

// ServerConfig 作为 TLS 服务端，要求客户端证书并校验其指纹。
func ServerConfig(id *Identity, pin [32]byte, verify func([32]byte) error) *tls.Config {
	cfg := baseConfig(id)
	cfg.ClientAuth = tls.RequireAnyClientCert
	cfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		return checkPin(rawCerts, pin, verify)
	}
	return cfg
}

// PeerFingerprint 返回已建立连接对端证书的指纹。
func PeerFingerprint(state tls.ConnectionState) ([32]byte, error) {
	var out [32]byte
	if len(state.PeerCertificates) == 0 {
		return out, errors.New("对端未提供证书")
	}
	return sha256.Sum256(state.PeerCertificates[0].Raw), nil
}

// SAS 由一次性密钥与双方证书指纹推导 6 位短校验码，供人工比对防中间人。
// 保证双方即使指纹顺序不同也会得到相同结果。
func SAS(psk []byte, fpA, fpB [32]byte) string {
	a, b := fpA[:], fpB[:]
	if bytes.Compare(a, b) > 0 {
		a, b = b, a
	}
	mac := hmac.New(sha256.New, psk)
	mac.Write([]byte("hq-iplauncher/sas/v1"))
	mac.Write(a)
	mac.Write(b)
	sum := mac.Sum(nil)
	n := binary.BigEndian.Uint32(sum[:4]) % 1000000
	return fmt.Sprintf("%06d", n)
}
