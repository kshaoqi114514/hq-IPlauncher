// Package stun 实现最小可用的 STUN 客户端（RFC 5389 Binding 请求），
// 支持通过 CHANGE-REQUEST 属性做 NAT 行为探测。仅使用标准库。
package stun

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

const (
	headerLen   = 20
	magicCookie = 0x2112A442

	typeBindingRequest = 0x0001
	typeBindingSuccess = 0x0101

	attrMappedAddress    = 0x0001
	attrChangeRequest    = 0x0003
	attrXorMappedAddress = 0x0020

	maxMessageLen = 1500
)

// Options 控制单次查询行为。
type Options struct {
	// Timeout 是等待响应的最长时间。
	Timeout time.Duration
	// ChangeIP 请求服务器从另一个 IP 返回响应（RFC 3489 Test II）。
	ChangeIP bool
	// ChangePort 请求服务器从另一个端口返回响应（RFC 3489 Test III）。
	ChangePort bool
}

// Result 是一次成功查询的结果。
type Result struct {
	Mapped netip.AddrPort
	Server string
	// From 是响应报文的真实来源地址，用于校验 CHANGE-REQUEST 是否生效。
	From netip.AddrPort
}

func buildRequest(txid [12]byte, opts Options) []byte {
	attrs := []byte{}
	if opts.ChangeIP || opts.ChangePort {
		attrs = make([]byte, 8)
		binary.BigEndian.PutUint16(attrs[0:], attrChangeRequest)
		binary.BigEndian.PutUint16(attrs[2:], 4)
		var flags uint32
		if opts.ChangeIP {
			flags |= 0x04
		}
		if opts.ChangePort {
			flags |= 0x02
		}
		binary.BigEndian.PutUint32(attrs[4:], flags)
	}
	msg := make([]byte, headerLen+len(attrs))
	binary.BigEndian.PutUint16(msg[0:], typeBindingRequest)
	binary.BigEndian.PutUint16(msg[2:], uint16(len(attrs)))
	binary.BigEndian.PutUint32(msg[4:], magicCookie)
	copy(msg[8:20], txid[:])
	copy(msg[headerLen:], attrs)
	return msg
}

func parseMapped(msg []byte) (netip.AddrPort, error) {
	if len(msg) < headerLen {
		return netip.AddrPort{}, errors.New("STUN 消息过短")
	}
	if binary.BigEndian.Uint16(msg[0:]) != typeBindingSuccess {
		return netip.AddrPort{}, errors.New("STUN 响应类型不匹配")
	}
	if binary.BigEndian.Uint32(msg[4:]) != magicCookie {
		return netip.AddrPort{}, errors.New("STUN 魔术字不匹配")
	}
	length := int(binary.BigEndian.Uint16(msg[2:]))
	if headerLen+length > len(msg) {
		return netip.AddrPort{}, errors.New("STUN 长度字段越界")
	}
	body := msg[headerLen : headerLen+length]
	var mapped, xorMapped netip.AddrPort
	for len(body) >= 4 {
		typ := binary.BigEndian.Uint16(body[0:])
		alen := int(binary.BigEndian.Uint16(body[2:]))
		if 4+alen > len(body) {
			return netip.AddrPort{}, errors.New("STUN 属性长度越界")
		}
		val := body[4 : 4+alen]
		switch typ {
		case attrXorMappedAddress:
			if ap, ok := decodeAddr(val, msg[8:20], true); ok {
				xorMapped = ap
			}
		case attrMappedAddress:
			if ap, ok := decodeAddr(val, nil, false); ok {
				mapped = ap
			}
		}
		pad := alen % 4
		if pad != 0 {
			pad = 4 - pad
		}
		next := 4 + alen + pad
		if next > len(body) {
			return netip.AddrPort{}, errors.New("STUN 属性填充越界")
		}
		body = body[next:]
	}
	if xorMapped.IsValid() {
		return xorMapped, nil
	}
	if mapped.IsValid() {
		return mapped, nil
	}
	return netip.AddrPort{}, errors.New("STUN 响应缺少映射地址")
}

func decodeAddr(val []byte, txid []byte, xor bool) (netip.AddrPort, bool) {
	if len(val) < 8 {
		return netip.AddrPort{}, false
	}
	family := val[1]
	port := binary.BigEndian.Uint16(val[2:])
	raw := val[4:]
	var ip netip.Addr
	switch family {
	case 0x01:
		if len(raw) < 4 {
			return netip.AddrPort{}, false
		}
		var b [4]byte
		copy(b[:], raw[:4])
		if xor {
			var cookie [4]byte
			binary.BigEndian.PutUint32(cookie[:], magicCookie)
			for i := 0; i < 4; i++ {
				b[i] ^= cookie[i]
			}
			port ^= uint16(magicCookie >> 16)
		}
		ip = netip.AddrFrom4(b)
	case 0x02:
		if len(raw) < 16 {
			return netip.AddrPort{}, false
		}
		var b [16]byte
		copy(b[:], raw[:16])
		if xor {
			var mask [16]byte
			binary.BigEndian.PutUint32(mask[0:], magicCookie)
			copy(mask[4:], txid)
			for i := 0; i < 16; i++ {
				b[i] ^= mask[i]
			}
			port ^= uint16(magicCookie >> 16)
		}
		ip = netip.AddrFrom16(b)
	default:
		return netip.AddrPort{}, false
	}
	if ip.IsUnspecified() {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip, port), true
}

// Query 使用新建的 UDP 套接字查询 STUN 服务器。
func Query(ctx context.Context, server string, opts Options) (Result, error) {
	addr, err := net.ResolveUDPAddr("udp", server)
	if err != nil {
		return Result{}, fmt.Errorf("解析 STUN 服务器失败: %w", err)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return Result{}, err
	}
	defer conn.Close()
	return queryConn(ctx, conn, addr, opts, server)
}

// QueryWithSocket 复用已有套接字（NAT 行为探测要求同一本地端口）。
func QueryWithSocket(ctx context.Context, conn *net.UDPConn, server string, opts Options) (Result, error) {
	addr, err := net.ResolveUDPAddr("udp", server)
	if err != nil {
		return Result{}, fmt.Errorf("解析 STUN 服务器失败: %w", err)
	}
	return queryConn(ctx, conn, addr, opts, server)
}

func queryConn(ctx context.Context, conn *net.UDPConn, addr *net.UDPAddr, opts Options, server string) (res Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = Result{}
			err = errors.New("STUN 响应解析异常")
		}
	}()
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	var txid [12]byte
	if _, err := rand.Read(txid[:]); err != nil {
		return Result{}, err
	}
	req := buildRequest(txid, opts)
	if _, err := conn.WriteToUDP(req, addr); err != nil {
		return Result{}, err
	}
	buf := make([]byte, maxMessageLen)
	for {
		if err := conn.SetReadDeadline(deadline); err != nil {
			return Result{}, err
		}
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return Result{}, err
		}
		if n < headerLen {
			continue
		}
		if binary.BigEndian.Uint32(buf[4:]) != magicCookie {
			continue
		}
		if string(buf[8:20]) != string(txid[:]) {
			continue // 事务 ID 不匹配，忽略（防注入）
		}
		mapped, err := parseMapped(buf[:n])
		if err != nil {
			return Result{}, err
		}
		out := Result{Mapped: mapped, Server: server}
		if from != nil {
			if ip, ok := netip.AddrFromSlice(from.IP); ok {
				out.From = netip.AddrPortFrom(ip.Unmap(), uint16(from.Port))
			}
		}
		return out, nil
	}
}

// ParseResponse 导出给测试使用：解析一条 STUN 响应。
func ParseResponse(msg []byte) (netip.AddrPort, error) {
	return parseMapped(msg)
}
