// Package rudp 是自研的可靠 UDP 传输层：选择性 ACK、超时重传、
// RTT 自适应与 AIMD 拥塞控制。它在 link 的 'R' 通道上提供一条可靠的字节流。
package rudp

import (
	"encoding/binary"
	"errors"
)

// 协议常量。
const (
	Version    = 1
	HeaderLen  = 32
	MaxPayload = 1200
	// MSS 用于拥塞窗口计算。
	MSS = MaxPayload
)

type pktType byte

const (
	pktSYN    pktType = 1
	pktSYNACK pktType = 2
	pktDATA   pktType = 3
	pktACK    pktType = 4
	pktFIN    pktType = 5
	pktRST    pktType = 6
	pktPING   pktType = 7
)

var (
	// ErrClosed 表示会话已关闭。
	ErrClosed = errors.New("可靠连接已关闭")
	// ErrProtocol 表示收到畸形报文。
	ErrProtocol = errors.New("协议报文不合法")
)

type header struct {
	typ     pktType
	seq     uint64
	ack     uint64
	ackBits uint64
	window  uint32
	hasData bool
}

func encodePacket(typ pktType, seq, ack, ackBits uint64, window uint32, payload []byte) []byte {
	b := make([]byte, HeaderLen+len(payload))
	b[0] = Version
	b[1] = byte(typ)
	binary.BigEndian.PutUint64(b[4:], seq)
	binary.BigEndian.PutUint64(b[12:], ack)
	binary.BigEndian.PutUint64(b[20:], ackBits)
	binary.BigEndian.PutUint32(b[28:], window)
	copy(b[HeaderLen:], payload)
	return b
}

// parsePacket 严格校验报文结构，畸形输入只返回错误。
func parsePacket(b []byte) (header, []byte, error) {
	var h header
	if len(b) < HeaderLen {
		return h, nil, ErrProtocol
	}
	if b[0] != Version {
		return h, nil, ErrProtocol
	}
	switch pktType(b[1]) {
	case pktSYN, pktSYNACK, pktDATA, pktACK, pktFIN, pktRST, pktPING:
		h.typ = pktType(b[1])
	default:
		return h, nil, ErrProtocol
	}
	h.seq = binary.BigEndian.Uint64(b[4:])
	if h.seq > 1<<62 {
		return h, nil, ErrProtocol
	}
	h.ack = binary.BigEndian.Uint64(b[12:])
	h.ackBits = binary.BigEndian.Uint64(b[20:])
	h.window = binary.BigEndian.Uint32(b[28:])
	if h.window > 1<<20 {
		return h, nil, ErrProtocol
	}
	payload := b[HeaderLen:]
	if len(payload) > MaxPayload {
		return h, nil, ErrProtocol
	}
	h.hasData = len(payload) > 0
	return h, payload, nil
}
