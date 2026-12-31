package p2p

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"hqip/internal/aeadchan"
	"hqip/internal/frag"
	"hqip/internal/mux"
	"hqip/internal/tlsutil"
	"io"
	"net"
	"time"
)

func (a *AccessSession) tryTCP(ctx context.Context) (*established, string, error) {
	list := orderCandidates(a.code.Cand, "tcp", map[string]int{"ipv6": 0, "lan": 1, "upnp": 2, "wan": 3, "pred": 4})
	if len(list) == 0 {
		return nil, "", errors.New("连接码中没有 TCP 候选地址")
	}
	// lastErr 保留最后一个候选的失败原因，最终随错误一起返回给界面。
	var lastErr error
	for _, c := range list {
		if !a.running() || ctx.Err() != nil {
			return nil, "", ErrStopped
		}
		a.setStatus(func(st *Status) { st.Message = "尝试 TCP 直连 " + c.Addr })
		// 局域网候选给稍长的拨号超时：Windows 对本机网卡地址上已关闭端口的拒绝
		// 要 ~2s 才返回（RST），1.5s 超时会被误判成普通超时；同时这也让“对端
		// 端口已关闭”的判断能落在同一轮拨号内。
		dialTimeout := 1500 * time.Millisecond
		if c.Kind == "lan" {
			dialTimeout = 2500 * time.Millisecond
		}
		d := net.Dialer{Timeout: dialTimeout}
		conn, err := d.DialContext(ctx, "tcp", c.Addr)
		if err != nil {
			lastErr = err
			a.logf("TCP 候选 %s 不可达：%v", c.Addr, err)
			// 直达候选明确返回 RST：对端主机在线但监听端口已关闭，说明共享端已停止
			// 或该连接码已被其他设备使用，再走 UDP 打洞 / 等回执没有意义。
			if isConnRefused(err) && directCandidate(c.Kind) {
				a.logf("TCP 直连被拒绝：对端端口已关闭（共享端已停止或连接码已被使用）")
				return nil, "", ErrCodeUsed
			}
			continue
		}
		est, err := a.handshakeTCP(conn)
		if err != nil {
			lastErr = err
			_ = conn.Close()
			a.logf("TCP 候选 %s 握手失败：%v", c.Addr, err)
			// 证书指纹与连接码不一致：连接码被篡改或已不是对方的码，继续试别的
			// 候选或等回执都没有意义，直接失败并给出明确提示。
			if errors.Is(err, ErrFingerprintMismatch) {
				a.logf("共享端证书指纹与连接码不一致：连接码可能被篡改，停止尝试")
				return nil, "", ErrFingerprintMismatch
			}
			if isConnRefused(err) && directCandidate(c.Kind) {
				return nil, "", ErrCodeUsed
			}
			continue
		}
		return est, pathForKind(c.Kind, "tcp"), nil
	}
	if lastErr != nil {
		return nil, "", fmt.Errorf("TCP 直连未成功（%d 个候选均失败，最后错误：%w）", len(list), lastErr)
	}
	return nil, "", errors.New("TCP 直连未成功")
}

func (a *AccessSession) handshakeTCP(conn net.Conn) (*established, error) {
	kp, err := aeadchan.NewKeyPair()
	if err != nil {
		return nil, err
	}
	var nonce [8]byte
	if _, err := randRead(nonce[:]); err != nil {
		return nil, err
	}
	m := &punchMsg{role: roleAccess, id: a.codeID, nonce: nonce, pub: kp.Pub, fp: a.id.Fingerprint}
	pkt, err := encodePunch(m, a.mac)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	if _, err := conn.Write(pkt); err != nil {
		return nil, err
	}
	reply := make([]byte, punchLen)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return nil, errors.New("未收到共享端应答")
	}
	rm, err := decodePunch(reply, a.mac, roleShare)
	if err != nil {
		return nil, err
	}
	if rm.id != a.codeID {
		return nil, errors.New("应答会话 ID 不匹配")
	}
	if subtle.ConstantTimeCompare(rm.fp[:], a.pin[:]) != 1 {
		return nil, ErrFingerprintMismatch
	}
	_ = conn.SetDeadline(time.Time{})
	tc, err := tlsClient(conn, a.id, a.pin)
	if err != nil {
		// TLS 指纹固定校验（tlsutil.checkPin）发现证书指纹不匹配时同样属于篡改/过期码。
		// 依据哨兵错误判定而非错误文案，避免 TLS 库措辞变化导致状态误判。
		if errors.Is(err, tlsutil.ErrPinMismatch) {
			return nil, ErrFingerprintMismatch
		}
		return nil, err
	}
	if err := verifyPeerFP(tc, rm.fp); err != nil {
		_ = tc.Close()
		return nil, ErrFingerprintMismatch
	}
	mc := mux.NewClient(tc)
	return &established{
		tc:       tc,
		mc:       mc,
		dg:       frag.New(muxDatagram{m: mc}, aeadchan.MaxPlaintext),
		path:     "TCP 直连",
		peerAddr: conn.RemoteAddr().String(),
		sas:      tlsutil.SAS(a.psk, rm.fp, a.id.Fingerprint),
	}, nil
}
