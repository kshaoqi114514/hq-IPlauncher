// Package natpmp 自研实现 NAT-PMP（RFC 6886）的地址查询与端口映射。
package natpmp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

const port = "5351"

// Client 绑定到一个网关地址。
type Client struct {
	gateway string
	timeout time.Duration
}

// New 创建 NAT-PMP 客户端。
func New(gateway string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	return &Client{gateway: gateway, timeout: timeout}
}

func (c *Client) request(ctx context.Context, payload []byte) ([]byte, error) {
	conn, err := net.Dial("udp4", net.JoinHostPort(c.gateway, port))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(c.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := conn.Write(payload); err != nil {
		return nil, err
	}
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, errors.New("网关未响应 NAT-PMP 请求")
	}
	if n < 8 || buf[0] != 0 {
		return nil, errors.New("NAT-PMP 响应格式不正确")
	}
	if buf[1] != payload[1]|0x80 {
		return nil, errors.New("NAT-PMP 响应操作码不匹配")
	}
	result := binary.BigEndian.Uint16(buf[2:4])
	if result != 0 {
		return nil, fmt.Errorf("NAT-PMP 网关返回错误码 %d", result)
	}
	return buf[:n], nil
}

// ExternalAddr 查询网关 WAN 口地址。
func (c *Client) ExternalAddr(ctx context.Context) (net.IP, error) {
	resp, err := c.request(ctx, []byte{0, 0})
	if err != nil {
		return nil, err
	}
	if len(resp) < 12 {
		return nil, errors.New("NAT-PMP 响应长度不足")
	}
	ip := net.IPv4(resp[8], resp[9], resp[10], resp[11])
	return ip, nil
}

// Map 请求把内网端口映射到外网；返回实际分配的外网端口。
func (c *Client) Map(ctx context.Context, network string, intPort, suggestedPort int, ttl time.Duration) (int, error) {
	var op byte
	switch network {
	case "udp":
		op = 1
	case "tcp":
		op = 2
	default:
		return 0, errors.New("NAT-PMP 只支持 TCP/UDP")
	}
	if intPort < 1 || intPort > 65535 || suggestedPort < 0 || suggestedPort > 65535 {
		return 0, errors.New("端口不合法")
	}
	seconds := int(ttl.Seconds())
	if seconds <= 0 {
		seconds = 3600
	}
	req := make([]byte, 12)
	req[1] = op
	binary.BigEndian.PutUint16(req[4:], uint16(intPort))
	binary.BigEndian.PutUint16(req[6:], uint16(suggestedPort))
	binary.BigEndian.PutUint32(req[8:], uint32(seconds))
	resp, err := c.request(ctx, req)
	if err != nil {
		return 0, err
	}
	if len(resp) < 16 {
		return 0, errors.New("NAT-PMP 响应长度不足")
	}
	return int(binary.BigEndian.Uint16(resp[10:])), nil
}

// String 返回网关地址，便于日志。
func (c *Client) String() string { return "natpmp://" + net.JoinHostPort(c.gateway, port) }
