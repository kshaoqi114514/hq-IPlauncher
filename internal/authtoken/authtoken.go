// Package authtoken 提供令牌/验证码随机生成、HMAC 计算与服务端令牌材料的
// 统一解析逻辑，供桌面端（app）与无界面服务端（servercmd）共用。
package authtoken

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"hqip/internal/config"
	"strings"
)

// RandomBytes 生成 n 字节加密随机数据；失败返回 nil。
func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil
	}
	return b
}

// RandomToken 生成 n 字节熵、URL 安全的随机令牌；随机源失败返回空字符串。
func RandomToken(n int) string {
	b := RandomBytes(n)
	if b == nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// HMACSHA 以 salt 为密钥计算 text 的 HMAC-SHA256。
func HMACSHA(salt []byte, text string) []byte {
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(text))
	return mac.Sum(nil)
}

// Material 解析或生成服务端令牌材料并写回配置：
//  1. 显式传入 plain（至少 8 个字符）：生成新盐/哈希并返回 plain 供界面回显；
//  2. 配置已有合法的哈希与盐：直接复用，shown 为空；
//  3. 否则自动生成 32 字节随机令牌，shown 为明文（仅此一次可展示）。
func Material(sv *config.ServerSettings, plain string) (hash, salt []byte, shown string, err error) {
	plain = strings.TrimSpace(plain)
	if plain != "" {
		if len(plain) < 8 {
			return nil, nil, "", errors.New("访问令牌至少需要 8 个字符")
		}
		return persist(sv, plain)
	}
	if sv.TokenHash != "" && sv.TokenSalt != "" {
		h, e1 := base64.RawURLEncoding.DecodeString(sv.TokenHash)
		s, e2 := base64.RawURLEncoding.DecodeString(sv.TokenSalt)
		if e1 == nil && e2 == nil && len(h) == 32 && len(s) == 32 {
			return h, s, "", nil
		}
	}
	token := RandomToken(32)
	if token == "" {
		return nil, nil, "", errors.New("随机数生成失败")
	}
	return persist(sv, token)
}

// persist 为 plain 生成新盐与哈希并写回 sv，返回哈希、盐与用于展示的明文。
func persist(sv *config.ServerSettings, plain string) (hash, salt []byte, shown string, err error) {
	salt = RandomBytes(32)
	if salt == nil {
		return nil, nil, "", errors.New("随机数生成失败")
	}
	hash = HMACSHA(salt, plain)
	sv.TokenHash = base64.RawURLEncoding.EncodeToString(hash)
	sv.TokenSalt = base64.RawURLEncoding.EncodeToString(salt)
	return hash, salt, plain, nil
}
