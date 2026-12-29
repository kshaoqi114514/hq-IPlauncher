package proto

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
)

// NewID 生成 9 字节随机会话 ID（Base64URL 后 12 个字符）。
func NewID() (string, error) {
	var b [9]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// NewPSK 生成 32 字节一次性预共享密钥。
func NewPSK() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// EncodeSecret 使用 Base64URL 无填充编码二进制密钥。
func EncodeSecret(b []byte) (string, error) {
	if len(b) == 0 {
		return "", errors.New("空密钥")
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
