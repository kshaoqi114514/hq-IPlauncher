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

// ValidTunnelID 校验隧道 ID：长度 1-32，仅允许字母、数字、连字符与下划线。
// 配置解析、管理 API 与中转服务端登记共用同一套规则，避免异常字符进入
// 日志、状态快照与界面。
func ValidTunnelID(id string) bool {
	if len(id) == 0 || len(id) > 32 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// ValidHost 校验主机名/IP 文本：IP 直接接受；主机名按 DNS 标签规则校验
// （每段非空且不超过 63 字符、不以连字符开头结尾、仅字母数字/连字符/下划线），
// 拒绝协议头、路径、连续点（a..b）、前导连字符（-foo）与控制字符。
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
	name := strings.TrimSuffix(h, ".")
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
				(c >= '0' && c <= '9') || c == '-' || c == '_'
			if !ok {
				return false
			}
		}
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
