// Package aeadchan 实现基于 X25519 + HKDF-SHA256 + AES-256-GCM 的加密数据报通道。
// 仅使用标准库，nonce 由单调递增的序列号构造，接收端用滑动窗口防重放。
package aeadchan

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	"hqip/internal/netx"
)

const (
	// MaxPlaintext 是单个加密数据报可承载的最大明文长度。
	MaxPlaintext = 1300
	headerLen    = 8
	tagLen       = 16
)

// KeyPair 是 X25519 临时密钥对。
type KeyPair struct {
	priv *ecdh.PrivateKey
	Pub  []byte
}

// NewKeyPair 生成 X25519 密钥对。
func NewKeyPair() (*KeyPair, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &KeyPair{priv: priv, Pub: priv.PublicKey().Bytes()}, nil
}

// Shared 计算与对端公钥的共享密钥。
func (k *KeyPair) Shared(peerPub []byte) ([]byte, error) {
	if len(peerPub) != 32 {
		return nil, errors.New("对端公钥长度不合法")
	}
	pub, err := ecdh.X25519().NewPublicKey(peerPub)
	if err != nil {
		return nil, errors.New("对端公钥不合法")
	}
	secret, err := k.priv.ECDH(pub)
	if err != nil {
		return nil, err
	}
	return secret, nil
}

// DeriveKey 用 HKDF-SHA256 派生 32 字节密钥。
func DeriveKey(secret, salt []byte, info string) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, secret, salt, info, 32)
	if err != nil {
		return nil, err
	}
	return key, nil
}

// Cipher 是对称加解密器。
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher 由 32 字节密钥构造 AES-256-GCM。
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("AEAD 密钥长度必须为 32 字节")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

func nonceFor(seq uint64) []byte {
	var n [12]byte
	binary.BigEndian.PutUint64(n[4:], seq)
	return n[:]
}

// Seal 生成 [seq(8) | AES-256-GCM 密文]。
func (c *Cipher) Seal(seq uint64, plaintext []byte) ([]byte, error) {
	if len(plaintext) > MaxPlaintext {
		return nil, errors.New("数据报过大")
	}
	out := make([]byte, headerLen, headerLen+len(plaintext)+tagLen)
	binary.BigEndian.PutUint64(out, seq)
	return c.aead.Seal(out, nonceFor(seq), plaintext, out[:headerLen]), nil
}

// Open 校验并解密 [seq(8) | 密文]。
func (c *Cipher) Open(pkt []byte) ([]byte, uint64, error) {
	if len(pkt) < headerLen+tagLen {
		return nil, 0, errors.New("数据报长度不足")
	}
	seq := binary.BigEndian.Uint64(pkt[:headerLen])
	pt, err := c.aead.Open(nil, nonceFor(seq), pkt[headerLen:], pkt[:headerLen])
	if err != nil {
		return nil, 0, errors.New("数据报认证失败")
	}
	return pt, seq, nil
}

// Replay 是 64 位滑动窗口防重放器。
type Replay struct {
	mu   sync.Mutex
	max  uint64
	bits uint64
	init bool
}

// Accept 判断序列号是否新鲜；重复或过旧的序列号返回 false。
func (r *Replay) Accept(seq uint64) bool {
	if seq == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.init {
		r.init, r.max, r.bits = true, seq, 1
		return true
	}
	if seq > r.max {
		shift := seq - r.max
		if shift >= 64 {
			r.bits = 1
		} else {
			r.bits = (r.bits << shift) | 1
		}
		r.max = seq
		return true
	}
	diff := r.max - seq
	if diff >= 64 {
		return false
	}
	mask := uint64(1) << diff
	if r.bits&mask != 0 {
		return false
	}
	r.bits |= mask
	return true
}

// Channel 是绑定到单个对端的数据报加密通道。
type Channel struct {
	ep   netx.PacketEndpoint
	send *Cipher
	recv *Cipher
	repl Replay

	mu  sync.Mutex
	seq uint64

	buf []byte
}

// NewChannel 创建通道；sendKey 用于发送，recvKey 用于接收。
func NewChannel(ep netx.PacketEndpoint, sendKey, recvKey []byte) (*Channel, error) {
	s, err := NewCipher(sendKey)
	if err != nil {
		return nil, err
	}
	r, err := NewCipher(recvKey)
	if err != nil {
		return nil, err
	}
	return &Channel{ep: ep, send: s, recv: r, buf: make([]byte, 2048)}, nil
}

// Send 加密并发送一个数据报。
func (ch *Channel) Send(p []byte) error {
	ch.mu.Lock()
	ch.seq++
	seq := ch.seq
	ch.mu.Unlock()
	pkt, err := ch.send.Seal(seq, p)
	if err != nil {
		return err
	}
	return ch.ep.SendPacket(pkt)
}

// Recv 接收并解密一个数据报，伪造或重放的包会被丢弃。
func (ch *Channel) Recv(deadline time.Time) ([]byte, error) {
	for {
		n, err := ch.ep.ReadPacket(ch.buf, deadline)
		if err != nil {
			return nil, err
		}
		pt, seq, err := ch.recv.Open(ch.buf[:n])
		if err != nil {
			continue
		}
		if !ch.repl.Accept(seq) {
			continue
		}
		out := make([]byte, len(pt))
		copy(out, pt)
		return out, nil
	}
}

// NewSessionKeys 由共享密钥派生双向密钥。
func NewSessionKeys(secret, salt []byte) (sendA, recvA []byte, err error) {
	if len(secret) == 0 {
		return nil, nil, errors.New("共享密钥为空")
	}
	a, err := DeriveKey(secret, salt, "hq-iplauncher/dgram/a2b")
	if err != nil {
		return nil, nil, err
	}
	b, err := DeriveKey(secret, salt, "hq-iplauncher/dgram/b2a")
	if err != nil {
		return nil, nil, err
	}
	return a, b, nil
}
