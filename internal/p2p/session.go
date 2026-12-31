package p2p

import (
	"crypto/tls"
	"errors"
	"fmt"
	"hqip/internal/aeadchan"
	"hqip/internal/mux"
	"hqip/internal/netx"
	"hqip/internal/tlsutil"
	"io"
	"net"
	"time"
)

// maxVisitorUDP 是访问端 / 共享端同时跟踪的 UDP 访客映射上限。
// 达到上限时按最近活跃时间淘汰最旧的一条，绝不静默丢弃新访客的数据报：
// 否则累计 256 个不同源端口（如长时间运行、NAT 映射刷新）后新访客 UDP 会全部丢失。
const maxVisitorUDP = 256

// datagramIO 抽象两种 UDP 承载：UDP 打洞链路或复用连接上的数据报帧。
type datagramIO interface {
	Send(p []byte) error
	Recv(timeout time.Duration) ([]byte, error)
}

type linkDatagram struct{ ch *aeadchan.Channel }

func (l linkDatagram) Send(p []byte) error {
	if len(p) > aeadchan.MaxPlaintext {
		return errors.New("数据报过大")
	}
	return l.ch.Send(p)
}

func (l linkDatagram) Recv(timeout time.Duration) ([]byte, error) {
	p, err := l.ch.Recv(time.Now().Add(timeout))
	if err != nil {
		if errors.Is(err, netx.ErrTimeout) {
			return nil, errDgramTimeout
		}
		return nil, err
	}
	return p, nil
}

type muxDatagram struct{ m *mux.Conn }

func (d muxDatagram) Send(p []byte) error { return d.m.SendDatagram(0, p) }

func (d muxDatagram) Recv(timeout time.Duration) ([]byte, error) {
	dg, err := d.m.RecvDatagram(timeout)
	if err != nil {
		if errors.Is(err, mux.ErrClosed) {
			return nil, io.EOF
		}
		return nil, errDgramTimeout
	}
	if dg.ID != 0 {
		return nil, errDgramTimeout
	}
	return dg.Payload, nil
}

// tlsServer 在已认证的底层连接上完成 TLS 1.3 服务端握手，并固定访问端证书指纹。
func tlsServer(raw net.Conn, id *tlsutil.Identity, peerFP [32]byte) (*tls.Conn, error) {
	cfg := tlsutil.ServerConfig(id, peerFP, nil)
	tc := tls.Server(raw, cfg)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		// 用 %w 保留错误链：上层可用 errors.Is(err, tlsutil.ErrPinMismatch) 精确识别指纹不一致。
		return nil, fmt.Errorf("TLS 握手失败：%w", err)
	}
	_ = tc.SetDeadline(time.Time{})
	return tc, nil
}

// tlsClient 在已认证的底层连接上完成 TLS 1.3 客户端握手，并固定共享端证书指纹。
func tlsClient(raw net.Conn, id *tlsutil.Identity, peerFP [32]byte) (*tls.Conn, error) {
	cfg := tlsutil.ClientConfig(id, peerFP, nil)
	tc := tls.Client(raw, cfg)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		// 同上：保留错误链供上层区分“指纹不匹配”与普通握手失败。
		return nil, fmt.Errorf("TLS 握手失败：%w", err)
	}
	_ = tc.SetDeadline(time.Time{})
	return tc, nil
}

// 校验对端证书指纹与打洞阶段声明一致。
func verifyPeerFP(tc *tls.Conn, want [32]byte) error {
	fp, err := tlsutil.PeerFingerprint(tc.ConnectionState())
	if err != nil {
		return err
	}
	if fp != want {
		return errors.New("对端证书指纹与握手声明不一致")
	}
	return nil
}

// logConnIssue 只在非正常收尾的转发错误上写日志；logf 为 nil 时静默。
func logConnIssue(logf func(string, ...any), what string, err error) {
	if logf == nil || netx.IsBenignConnErr(err) {
		return
	}
	logf("%s：%v", what, err)
}
