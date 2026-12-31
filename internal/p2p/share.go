package p2p

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"hqip/internal/aeadchan"
	"hqip/internal/link"
	"hqip/internal/mux"
	"hqip/internal/proto"
	"hqip/internal/tlsutil"
	"time"
)

// maxSharePeers 是同一连接码下允许同时接入的访问端上限。
const maxSharePeers = 8

type established struct {
	tc       *tls.Conn
	mc       *mux.Conn
	dg       datagramIO
	path     string
	peerAddr string
	sas      string
}

// StartShare 准备共享端：探测 NAT、生成候选地址与一次性连接码，然后等待访问端。
func StartShare(ctx context.Context, cfg ShareConfig) (*ShareSession, error) {
	if cfg.LocalPort < 1 || cfg.LocalPort > 65535 {
		return nil, errors.New("本机端口必须在 1-65535 之间")
	}
	protoName, err := proto.NormalizeProto(cfg.Proto)
	if err != nil {
		return nil, err
	}
	servers := cfg.STUN
	if len(servers) == 0 {
		servers = defaultSTUN()
	}
	id, err := tlsutil.NewIdentity("hq-IPlauncher")
	if err != nil {
		return nil, errors.New("生成会话证书失败")
	}
	g, err := gather(ctx, servers)
	if err != nil {
		return nil, err
	}
	psk, err := proto.NewPSK()
	if err != nil {
		g.cleanup()
		return nil, errors.New("生成一次性密钥失败")
	}
	idStr, err := proto.NewID()
	if err != nil {
		g.cleanup()
		return nil, errors.New("生成会话 ID 失败")
	}
	codeID, err := decodeCodeID(idStr)
	if err != nil {
		g.cleanup()
		return nil, err
	}
	now := time.Now()
	pskEnc, err := proto.EncodeSecret(psk)
	if err != nil {
		g.cleanup()
		return nil, errors.New("生成连接码密钥失败")
	}
	code := &proto.Code{
		V:     proto.CodeVersion,
		ID:    idStr,
		Proto: protoName,
		Port:  cfg.LocalPort,
		NAT:   string(g.report.Kind),
		Cand:  g.candidates,
		PSK:   pskEnc,
		FP:    id.FPHex(),
		Name:  "hq-IPlauncher 直连",
		IAT:   now.Unix(),
		EXP:   now.Add(proto.CodeTTL).Unix(),
	}
	codeStr, err := code.Encode()
	if err != nil {
		g.cleanup()
		return nil, err
	}
	kp, err := aeadchan.NewKeyPair()
	if err != nil {
		g.cleanup()
		return nil, err
	}
	var punchNonce [8]byte
	if _, err := randRead(punchNonce[:]); err != nil {
		g.cleanup()
		return nil, errors.New("生成打洞随机数失败")
	}
	mac := macKey(psk)
	punchPkt, err := encodePunch(&punchMsg{role: roleShare, id: codeID, nonce: punchNonce, pub: kp.Pub, fp: id.Fingerprint}, mac)
	if err != nil {
		g.cleanup()
		return nil, errors.New("生成打洞报文失败")
	}
	s := &ShareSession{
		cfg:         cfg,
		g:           g,
		id:          id,
		kp:          kp,
		code:        code,
		codeID:      codeID,
		psk:         psk,
		mac:         mac,
		punchPkt:    punchPkt,
		punchNonce:  punchNonce,
		router:      link.NewRouter(g.udpConn),
		peers:       make([]*sharePeer, 0, maxSharePeers),
		pendingFP:   make(map[string]bool),
		receipts:    make(map[string]bool),
		receiptDone: make(map[string]chan struct{}),
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
		ln:          g.tcpLn,
		uc:          g.udpConn,
	}
	publicAddr := ""
	if g.report.Public.IsValid() {
		publicAddr = g.report.Public.String()
	}
	hasUPnP := false
	for _, c := range g.candidates {
		if c.Kind == "upnp" {
			hasUPnP = true
			break
		}
	}
	s.status = Status{
		Phase:      PhaseWaiting,
		Code:       codeStr,
		NATKind:    string(g.report.Kind),
		NATLabel:   g.report.Kind.Label(),
		PublicAddr: publicAddr,
		UPnP:       hasUPnP,
		Candidates: statusCandidates(g.candidates),
		Message:    "连接码已生成，请发送给访问端（10 分钟内有效，可接入多台设备）",
		CodeUsed:   false,
		ExpiresAt:  code.EXP,
		Peers:      []PeerInfo{},
		PeerCount:  0,
	}
	s.watchdog = time.AfterFunc(time.Until(time.Unix(code.EXP, 0)), s.onCodeExpired)
	s.logf("P2P 共享端已就绪：%s，候选 %d 个，连接码有效期 10 分钟，最多接入 %d 台设备",
		g.report.Describe(), len(g.candidates), maxSharePeers)
	go s.serve(protoName)
	return s, nil
}

func (s *ShareSession) stopped() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

// emit 把状态快照交给上层回调；调用前不得持有 s.mu。
func (s *ShareSession) emit(st Status) {
	if s.cfg.OnUpdate != nil {
		s.cfg.OnUpdate(st)
	}
}

// peersLocked 返回当前在线设备的只读快照，调用方必须持有 s.mu。
func (s *ShareSession) peersLocked() []PeerInfo {
	out := make([]PeerInfo, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, PeerInfo{SAS: p.sas, Path: p.path, PeerAddr: p.peerAddr, Since: p.since})
	}
	return out
}

// refreshLegacyLocked 把旧单设备字段更新为最新接入的那台（peers 非空）或清空，调用方必须持有 s.mu。
func (s *ShareSession) refreshLegacyLocked() {
	if n := len(s.peers); n > 0 {
		last := s.peers[n-1]
		s.status.SAS, s.status.Path, s.status.PeerAddr = last.sas, last.path, last.peerAddr
	} else {
		s.status.SAS, s.status.Path, s.status.PeerAddr = "", "", ""
	}
}

// fail 把会话置为失败并停止所有资源。已写入的 error 原因不会被子状态覆盖。
func (s *ShareSession) fail(reason string) {
	s.setStatus(func(st *Status) {
		st.Phase = PhaseError
		st.Error = reason
		st.Message = "共享已停止"
	})
	s.logError("P2P 共享端失败：%s", reason)
	s.Stop()
}

// Stop 停止共享端并释放全部资源；状态置为 stopped（已处于 error 时保留失败原因）。
func (s *ShareSession) Stop() {
	s.stopOnce.Do(func() {
		close(s.stop)
		if s.watchdog != nil {
			s.watchdog.Stop()
		}
		if s.ln != nil {
			_ = s.ln.Close()
		}
		s.mu.Lock()
		peers := append([]*sharePeer(nil), s.peers...)
		s.peers = nil
		doneChans := make([]chan struct{}, 0, len(s.receiptDone))
		for fp, ch := range s.receiptDone {
			doneChans = append(doneChans, ch)
			delete(s.receiptDone, fp)
		}
		s.mu.Unlock()
		for _, ch := range doneChans {
			close(ch)
		}
		for _, p := range peers {
			if p.mc != nil {
				_ = p.mc.Close()
			}
			if p.tc != nil {
				_ = p.tc.Close()
			}
			if p.lm != nil {
				_ = p.lm.Close()
			}
		}
		if s.router != nil {
			_ = s.router.Close()
		} else if s.uc != nil {
			_ = s.uc.Close()
		}
		s.setStatus(func(st *Status) {
			if st.Phase != PhaseError {
				st.Phase = PhaseStopped
				st.Message = "已停止"
				st.Error = ""
			}
			// 连接码/回执一旦停止即失效，清空避免界面继续展示可复制的旧码。
			st.Code = ""
			st.Receipt = ""
			st.Peers = []PeerInfo{}
			st.PeerCount = 0
			st.SAS, st.Path, st.PeerAddr = "", "", ""
		})
	})
}

// addPeer 把已完成握手的访问端加入在线列表；失败时调用方负责关闭连接并释放预留名额。
func (s *ShareSession) addPeer(p *sharePeer) bool {
	s.mu.Lock()
	if s.stopped() || s.expired || !s.pendingFP[p.fp] || len(s.peers) >= maxSharePeers {
		s.mu.Unlock()
		return false
	}
	for _, x := range s.peers {
		if x.fp == p.fp {
			s.mu.Unlock()
			return false
		}
	}
	delete(s.pendingFP, p.fp)
	s.peers = append(s.peers, p)
	count := len(s.peers)
	s.status.Phase = PhaseConnected
	s.status.CodeUsed = true
	s.status.Peers = s.peersLocked()
	s.status.PeerCount = count
	s.refreshLegacyLocked()
	s.status.Message = fmt.Sprintf("已连接 %d 台设备，仍可继续接入新设备", count)
	st := s.status
	s.mu.Unlock()
	s.emit(st)
	return true
}

// removePeer 在单台访问端断开后更新在线列表与阶段：
// 仍有设备在线保持 connected；全部断开且码未过期回到 waiting；码已过期则结束会话。
func (s *ShareSession) removePeer(p *sharePeer) {
	s.mu.Lock()
	idx := -1
	for i, x := range s.peers {
		if x == p {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return
	}
	s.peers = append(s.peers[:idx], s.peers[idx+1:]...)
	count := len(s.peers)
	if count == 0 {
		if s.expired {
			s.mu.Unlock()
			s.fail("连接码已过期，请重新生成")
			return
		}
		s.status.Phase = PhaseWaiting
		s.status.Peers = []PeerInfo{}
		s.status.PeerCount = 0
		s.refreshLegacyLocked()
		s.status.Message = "对端已断开，等待新的访问端接入"
		st := s.status
		s.mu.Unlock()
		s.emit(st)
		return
	}
	s.status.Peers = s.peersLocked()
	s.status.PeerCount = count
	s.refreshLegacyLocked()
	s.status.Message = fmt.Sprintf("已连接 %d 台设备，仍可继续接入新设备", count)
	st := s.status
	s.mu.Unlock()
	s.emit(st)
}

func (s *ShareSession) serve(protoName string) {
	defer close(s.done)
	defer s.g.cleanup()
	defer func() {
		if r := recover(); r != nil {
			s.logError("P2P 共享端内部错误：%v", r)
			s.setStatus(func(st *Status) {
				if st.Phase != PhaseStopped {
					st.Phase = PhaseError
					st.Error = "共享端发生内部错误，请重新生成连接码"
				}
			})
			s.Stop()
		}
	}()
	go s.acceptTCP(protoName)
	go s.acceptUDP(protoName)
	<-s.stop
}
