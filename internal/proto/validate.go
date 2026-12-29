package proto

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ValidPort 判断端口是否在 1-65535 的合法范围内。
func ValidPort(p int) bool { return p >= 1 && p <= 65535 }

// ParsePort 解析用户输入的端口文本（拒绝空白、符号与前导零以外的噪声）。
func ParsePort(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("端口不能为空")
	}
	if len(s) > 5 {
		return 0, errors.New("端口超出 1-65535 范围")
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, errors.New("端口必须是数字")
	}
	if !ValidPort(n) {
		return 0, errors.New("端口超出 1-65535 范围")
	}
	return n, nil
}

// NormalizeProto 归一化协议取值，仅接受 tcp / udp / both。
func NormalizeProto(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "tcp":
		return "tcp", nil
	case "udp":
		return "udp", nil
	case "both", "tcp+udp", "tcpudp":
		return "both", nil
	default:
		return "", errors.New("协议必须是 TCP、UDP 或 TCP+UDP")
	}
}

// ValidatePortRange 校验端口区间：起始不大于结束，且都在 1-65535 内。
func ValidatePortRange(start, end int) error {
	if !ValidPort(start) || !ValidPort(end) {
		return errors.New("端口超出 1-65535 范围")
	}
	if start > end {
		return errors.New("起始端口不能大于结束端口")
	}
	if end-start > 1024 {
		return errors.New("单个隧道最多支持 1024 个端口")
	}
	return nil
}

// ValidateTunnel 校验一条隧道的端口与协议组合。
// proto 为 both 时要求 TCP 与 UDP 使用同一组端口（本函数只看同一组字段，天然满足）。
func ValidateTunnel(proto, portMode string, start, end int) error {
	if _, err := NormalizeProto(proto); err != nil {
		return err
	}
	switch portMode {
	case "single":
		if !ValidPort(start) {
			return errors.New("端口超出 1-65535 范围")
		}
		return nil
	case "range":
		return ValidatePortRange(start, end)
	default:
		return errors.New("端口模式必须是单端口或端口范围")
	}
}

// ValidHost 校验主机名/IP 文本，拒绝包含协议头、路径或控制字符的输入。
func ValidHost(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	base := h
	if i := strings.IndexByte(base, '%'); i > 0 {
		base = base[:i] // 去掉 IPv6 zone
	}
	if net.ParseIP(base) != nil {
		return true
	}
	for _, r := range h {
		if r <= 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '@' || r == ':' {
			return false
		}
	}
	if strings.Contains(h, "://") {
		return false
	}
	return true
}

// ValidAddr 校验 host:port 形式，IPv6 必须带方括号。
func ValidAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("地址 %q 不合法", addr)
	}
	if host == "" {
		return fmt.Errorf("地址 %q 缺少主机", addr)
	}
	if !ValidHost(host) {
		return fmt.Errorf("地址 %q 的主机不合法", addr)
	}
	n, err := ParsePort(port)
	if err != nil {
		return fmt.Errorf("地址 %q 的端口不合法", addr)
	}
	if !ValidPort(n) {
		return fmt.Errorf("地址 %q 的端口不合法", addr)
	}
	return nil
}

// JoinHostPort 组合并校验主机与端口。
func JoinHostPort(host string, port int) (string, error) {
	if !ValidHost(host) {
		return "", errors.New("主机地址不合法")
	}
	if !ValidPort(port) {
		return "", errors.New("端口超出 1-65535 范围")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}
