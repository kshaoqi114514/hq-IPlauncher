// Package upnp 自研实现 SSDP 发现 + IGD WANIPConnection SOAP 端口映射。
package upnp

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	ssdpAddr   = "239.255.255.250:1900"
	maxDescLen = 256 << 10
)

type service struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

type device struct {
	DeviceType string    `xml:"deviceType"`
	Services   []service `xml:"serviceList>service"`
	Devices    []device  `xml:"deviceList>device"`
}

type rootDesc struct {
	URLBase string `xml:"URLBase"`
	Device  device `xml:"device"`
}

// Client 表示一个可用的 IGD 设备。
type Client struct {
	control   *url.URL
	soapType  string
	localIP   string
	gateway   string
	http      *http.Client
	extIP     string
	extIPTime time.Time
}

func (d *device) findService() *service {
	for i := range d.Services {
		t := d.Services[i].ServiceType
		if strings.Contains(t, "WANIPConnection") || strings.Contains(t, "WANPPPConnection") {
			return &d.Services[i]
		}
	}
	for i := range d.Devices {
		if s := d.Devices[i].findService(); s != nil {
			return s
		}
	}
	return nil
}

// Discover 通过 SSDP 搜索互联网网关设备。
func Discover(ctx context.Context, timeout time.Duration) (*Client, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	targets := []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
	}
	raddr, err := net.ResolveUDPAddr("udp4", ssdpAddr)
	if err != nil {
		return nil, err
	}
	for _, st := range targets {
		msg := "M-SEARCH * HTTP/1.1\r\n" +
			"HOST: " + ssdpAddr + "\r\n" +
			"MAN: \"ssdp:discover\"\r\n" +
			"MX: 2\r\n" +
			"ST: " + st + "\r\n\r\n"
		_, _ = conn.WriteToUDP([]byte(msg), raddr)
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	buf := make([]byte, 2048)
	seen := map[string]bool{}
	for {
		_ = conn.SetReadDeadline(deadline)
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return nil, errors.New("未发现支持 UPnP 的路由器")
		}
		text := string(buf[:n])
		loc := headerValue(text, "location")
		if loc == "" || seen[loc] {
			continue
		}
		seen[loc] = true
		gateway := ""
		if from != nil {
			gateway = from.IP.String()
		}
		c, err := fetchDescription(ctx, loc, gateway)
		if err != nil {
			continue
		}
		return c, nil
	}
}

func headerValue(resp, key string) string {
	for _, line := range strings.Split(resp, "\r\n") {
		if i := strings.IndexByte(line, ':'); i > 0 {
			if strings.EqualFold(strings.TrimSpace(line[:i]), key) {
				return strings.TrimSpace(line[i+1:])
			}
		}
	}
	return ""
}

func fetchDescription(ctx context.Context, location, gateway string) (*Client, error) {
	u, err := url.Parse(location)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("SSDP 返回的地址不合法")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDescLen))
	if err != nil {
		return nil, err
	}
	var desc rootDesc
	if err := xml.Unmarshal(body, &desc); err != nil {
		return nil, errors.New("路由器描述文件解析失败")
	}
	svc := desc.Device.findService()
	if svc == nil || svc.ControlURL == "" {
		return nil, errors.New("路由器不支持 WANIPConnection")
	}
	base := desc.URLBase
	if base == "" {
		base = u.String()
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		baseURL = u
	}
	ctrl, err := baseURL.Parse(svc.ControlURL)
	if err != nil {
		return nil, err
	}
	if ctrl.Scheme != "http" && ctrl.Scheme != "https" {
		return nil, errors.New("控制地址不合法")
	}
	localIP := ""
	if gateway != "" {
		if c, err := net.DialTimeout("udp4", net.JoinHostPort(gateway, "1900"), time.Second); err == nil {
			if la, ok := c.LocalAddr().(*net.UDPAddr); ok {
				localIP = la.IP.String()
			}
			c.Close()
		}
	}
	if localIP == "" {
		return nil, errors.New("无法确定本机局域网地址")
	}
	return &Client{
		control:  ctrl,
		soapType: svc.ServiceType,
		localIP:  localIP,
		gateway:  gateway,
		http:     hc,
	}, nil
}

// LocalIP 返回本机用于与路由器通信的局域网地址。
func (c *Client) LocalIP() string { return c.localIP }

// Gateway 返回路由器地址（供 NAT-PMP 使用）。
func (c *Client) Gateway() string { return c.gateway }

func (c *Client) soap(ctx context.Context, action, inner string) ([]byte, error) {
	body := `<?xml version="1.0"?>` +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">` +
		`<s:Body><u:` + action + ` xmlns:u="` + c.soapType + `">` + inner +
		`</u:` + action + `></s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.control.String(), bytes.NewReader([]byte(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+c.soapType+`#`+action+`"`)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDescLen))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("路由器返回状态 %d", resp.StatusCode)
	}
	return data, nil
}

// AddMapping 添加一条端口映射。ttl 为 0 表示长期有效。
func (c *Client) AddMapping(ctx context.Context, network string, extPort, intPort int, desc string, ttl time.Duration) error {
	if !validPort(extPort) || !validPort(intPort) {
		return errors.New("端口不合法")
	}
	proto := "TCP"
	if strings.EqualFold(network, "udp") {
		proto = "UDP"
	}
	inner := `<NewRemoteHost></NewRemoteHost>` +
		`<NewExternalPort>` + strconv.Itoa(extPort) + `</NewExternalPort>` +
		`<NewProtocol>` + proto + `</NewProtocol>` +
		`<NewInternalPort>` + strconv.Itoa(intPort) + `</NewInternalPort>` +
		`<NewInternalClient>` + c.localIP + `</NewInternalClient>` +
		`<NewEnabled>1</NewEnabled>` +
		`<NewPortMappingDescription>` + xmlEscape(desc) + `</NewPortMappingDescription>` +
		`<NewLeaseDuration>` + strconv.Itoa(int(ttl.Seconds())) + `</NewLeaseDuration>`
	_, err := c.soap(ctx, "AddPortMapping", inner)
	return err
}

// DeleteMapping 删除端口映射。
func (c *Client) DeleteMapping(ctx context.Context, network string, extPort int) error {
	proto := "TCP"
	if strings.EqualFold(network, "udp") {
		proto = "UDP"
	}
	inner := `<NewRemoteHost></NewRemoteHost>` +
		`<NewExternalPort>` + strconv.Itoa(extPort) + `</NewExternalPort>` +
		`<NewProtocol>` + proto + `</NewProtocol>`
	_, err := c.soap(ctx, "DeletePortMapping", inner)
	return err
}

// ExternalIP 查询路由器 WAN 口地址。
func (c *Client) ExternalIP(ctx context.Context) (string, error) {
	if c.extIP != "" && time.Since(c.extIPTime) < 5*time.Minute {
		return c.extIP, nil
	}
	data, err := c.soap(ctx, "GetExternalIPAddress", "")
	if err != nil {
		return "", err
	}
	var out struct {
		IP string `xml:"Body>GetExternalIPAddressResponse>NewExternalIPAddress"`
	}
	if err := xml.Unmarshal(data, &out); err != nil {
		return "", errors.New("无法解析路由器返回的公网地址")
	}
	ip := strings.TrimSpace(out.IP)
	if net.ParseIP(ip) == nil {
		return "", errors.New("路由器未返回有效的公网地址")
	}
	c.extIP = ip
	c.extIPTime = time.Now()
	return ip, nil
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }
