// Package proto 定义 hq-IPlauncher 的公共线上格式：控制通道的长度前缀 JSON 帧、
// P2P 连接码，以及端口/协议等输入的严格校验。所有解析函数只返回错误，不会 panic。
package proto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	// MaxFrameSize 是控制通道单个 JSON 帧允许的最大字节数（64 KiB）。
	MaxFrameSize = 64 << 10
	// MaxTunnels 是单侧允许登记的隧道数量上限，防止资源耗尽。
	MaxTunnels = 32
)

var (
	// ErrFrameTooLarge 表示对端声明的帧长度超过上限。
	ErrFrameTooLarge = errors.New("帧长度超出上限")
	// ErrFrameEmpty 表示收到零长度帧。
	ErrFrameEmpty = errors.New("收到空帧")
	// ErrCodeExpired 表示连接码已过期。
	ErrCodeExpired = errors.New("连接码已过期")
)

// WriteJSON 以 4 字节大端长度前缀 + JSON 载荷的方式写入一帧。
func WriteJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return ErrFrameEmpty
	}
	if len(b) > MaxFrameSize {
		return ErrFrameTooLarge
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// ReadJSON 读取一个长度前缀帧并解析到 v。长度在分配内存之前校验，
// 畸形输入只会返回错误。
func ReadJSON(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 {
		return ErrFrameEmpty
	}
	if n > MaxFrameSize {
		return fmt.Errorf("%w: %d 字节", ErrFrameTooLarge, n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, v)
}
