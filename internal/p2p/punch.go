// Package p2p 实现无需服务器的点对点直连：候选地址收集、NAT 探测、
// 打洞握手、TLS 1.3 隧道与本地端口映射。
package p2p

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"sort"

	"hqip/internal/aeadchan"
)

const (
	punchMagic   = 'H'
	punchVersion = 1
	punchLen     = 149

	roleShare  = 1
	roleAccess = 2
)

type punchMsg struct {
	role  byte
	id    [9]byte
	nonce [8]byte
	pub   []byte
	fp    [32]byte
}

// macKey 由一次性密钥派生，用于认证打洞报文。
func macKey(psk []byte) []byte {
	k, err := aeadchan.DeriveKey(psk, nil, "hq-iplauncher/punch/mac")
	if err != nil {
		sum := sha256.Sum256(psk)
		return sum[:]
	}
	return k
}

func encodePunch(m *punchMsg, key []byte) ([]byte, error) {
	if len(m.pub) != 32 {
		return nil, errors.New("公钥长度不合法")
	}
	b := make([]byte, punchLen)
	b[0] = punchMagic
	b[1] = punchVersion
	b[2] = m.role
	copy(b[4:13], m.id[:])
	copy(b[13:21], m.nonce[:])
	copy(b[21:53], m.pub)
	copy(b[53:85], m.fp[:])
	mac := hmac.New(sha256.New, key)
	mac.Write(b[:117])
	copy(b[117:], mac.Sum(nil))
	return b, nil
}

func decodePunch(pkt, key []byte, wantRole byte) (*punchMsg, error) {
	if len(pkt) != punchLen {
		return nil, errors.New("打洞报文长度不合法")
	}
	if pkt[0] != punchMagic || pkt[1] != punchVersion {
		return nil, errors.New("打洞报文版本不匹配")
	}
	if pkt[2] != wantRole {
		return nil, errors.New("打洞角色不匹配")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(pkt[:117])
	if subtle.ConstantTimeCompare(mac.Sum(nil), pkt[117:]) != 1 {
		return nil, errors.New("打洞报文认证失败")
	}
	m := &punchMsg{role: pkt[2], pub: make([]byte, 32)}
	copy(m.id[:], pkt[4:13])
	copy(m.nonce[:], pkt[13:21])
	copy(m.pub, pkt[21:53])
	copy(m.fp[:], pkt[53:85])
	if m.id == [9]byte{} {
		return nil, errors.New("打洞报文缺少会话 ID")
	}
	return m, nil
}

// sessionKeys 由 ECDH 共享密钥与双方 nonce 派生双向 AEAD 密钥。
// 盐值对双方顺序无关，方向通过 info 区分。
func sessionKeys(secret, codeID []byte, nonceA, nonceB []byte, sharer bool) (send, recv []byte, err error) {
	a, b := nonceA, nonceB
	if len(a) != 8 || len(b) != 8 {
		return nil, nil, errors.New("nonce 长度不合法")
	}
	if string(a) > string(b) {
		a, b = b, a
	}
	salt := make([]byte, 0, len(codeID)+16)
	salt = append(salt, codeID...)
	salt = append(salt, a...)
	salt = append(salt, b...)
	a2s, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/p2p/dgram/a2s")
	if err != nil {
		return nil, nil, err
	}
	s2a, err := aeadchan.DeriveKey(secret, salt, "hq-iplauncher/p2p/dgram/s2a")
	if err != nil {
		return nil, nil, err
	}
	if sharer {
		return s2a, a2s, nil
	}
	return a2s, s2a, nil
}

func decodeCodeID(s string) ([9]byte, error) {
	var out [9]byte
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) != 9 {
		return out, errors.New("连接码 ID 不合法")
	}
	copy(out[:], raw)
	return out, nil
}

// predictPorts 在对称 NAT 场景下按固定步长预测对端端口。
func predictPorts(port int, step, count int) []int {
	if port <= 0 || count <= 0 {
		return nil
	}
	if step <= 0 {
		step = 1
	}
	seen := map[int]bool{port: true}
	out := make([]int, 0, count*2)
	for i := 1; i <= count; i++ {
		for _, p := range []int{port + i*step, port - i*step} {
			if p < 1 || p > 65535 || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out
}
