package p2p

import (
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"hqip/internal/proto"
	"net"
	"time"
)

// onCodeExpired 在连接码到期时执行：只停止接纳新设备，已建立的隧道不受影响；
// 若当前没有任何在线设备则直接以过期失败结束会话。
func (s *ShareSession) onCodeExpired() {
	s.mu.Lock()
	if s.expired || s.stopped() {
		s.mu.Unlock()
		return
	}
	s.expired = true
	empty := len(s.peers) == 0
	if empty {
		s.mu.Unlock()
		s.fail("连接码已过期，请重新生成")
		return
	}
	// 还在等回执的设备无法再接入，停止其反向打洞协程。
	for fp, ch := range s.receiptDone {
		close(ch)
		delete(s.receiptDone, fp)
	}
	s.status.Message = "连接码已过期，新设备无法接入，已连接设备不受影响"
	st := s.status
	s.mu.Unlock()
	if s.ln != nil {
		_ = s.ln.Close() // 关闭 TCP 监听拒绝新接入；UDP 新打洞由 expired 标志拦截
	}
	s.emit(st)
}

func (s *ShareSession) reservePeer(fpHex string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expired || s.stopped() {
		return false
	}
	if s.pendingFP[fpHex] {
		return false
	}
	for _, p := range s.peers {
		if p.fp == fpHex {
			return false
		}
	}
	if len(s.peers)+len(s.pendingFP) >= maxSharePeers {
		return false
	}
	s.pendingFP[fpHex] = true
	return true
}

func (s *ShareSession) releasePeer(fpHex string) {
	s.mu.Lock()
	delete(s.pendingFP, fpHex)
	s.mu.Unlock()
}

// resolveReceiptTargets 解析回执码中候选地址为去重后的 UDP 目标列表。
func resolveReceiptTargets(r *proto.Receipt) ([]*net.UDPAddr, error) {
	targets := make([]*net.UDPAddr, 0, len(r.Cand))
	seen := make(map[string]bool, len(r.Cand))
	for _, c := range r.Cand {
		if seen[c.Addr] {
			continue
		}
		ra, err := net.ResolveUDPAddr("udp4", c.Addr)
		if err != nil || ra == nil || ra.IP == nil {
			continue
		}
		seen[c.Addr] = true
		targets = append(targets, ra)
	}
	if len(targets) == 0 {
		return nil, errors.New("回执码中没有可用的 UDP 地址")
	}
	return targets, nil
}

// receiptStateErrLocked 校验会话当前是否处于可接受回执码的状态；调用方必须持有 s.mu。
func (s *ShareSession) receiptStateErrLocked() error {
	if s.stopped() || s.expired {
		return errors.New("共享端当前不在可接受回执码的状态")
	}
	if s.status.Phase != PhaseWaiting && s.status.Phase != PhaseConnected {
		return errors.New("共享端当前不在可接受回执码的状态")
	}
	return nil
}

// ApplyReceipt 接受访问端回传的回执码（HQ2-），向该访问端的候选地址主动打洞。
// waiting 与 connected 状态下都可提交，同一会话按访问端证书指纹去重后支持多次提交，
// 每份回执对应接入一台新设备。
func (s *ShareSession) ApplyReceipt(text string) error {
	r, err := proto.DecodeReceipt(text, s.psk)
	if err != nil {
		return err
	}
	if r.ID != s.code.ID {
		return errors.New("回执码与当前连接码不匹配")
	}
	if err := r.CheckFresh(time.Now()); err != nil {
		return err
	}
	fp, err := r.Fingerprint()
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(fp[:], s.id.Fingerprint[:]) == 1 {
		return errors.New("这是共享端自己的指纹，请粘贴访问端显示的回执码")
	}
	targets, err := resolveReceiptTargets(r)
	if err != nil {
		return err
	}
	fpHex := hex.EncodeToString(fp[:])

	s.mu.Lock()
	if err := s.receiptStateErrLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	if s.receipts[fpHex] {
		s.mu.Unlock()
		return errors.New("该回执码已提交过，正在打洞，请勿重复提交")
	}
	if s.pendingFP[fpHex] {
		s.mu.Unlock()
		return errors.New("该设备正在接入，请勿重复提交")
	}
	for _, p := range s.peers {
		if p.fp == fpHex {
			s.mu.Unlock()
			return errors.New("该设备已连接，无需重复提交回执码")
		}
	}
	if len(s.peers)+len(s.pendingFP) >= maxSharePeers {
		s.mu.Unlock()
		return fmt.Errorf("已达到最大接入设备数（%d 台），无法再接入新设备", maxSharePeers)
	}
	s.receipts[fpHex] = true
	done := make(chan struct{})
	s.receiptDone[fpHex] = done
	s.status.Message = "已收到访问端回执码，正在双向打洞…"
	st := s.status
	s.mu.Unlock()

	s.logf("已接受访问端回执码：%d 个目标地址，开始反向打洞", len(targets))
	s.emit(st)
	go s.punchPeer(targets, done)
	return nil
}

// punchPeer 按回执向该访问端的候选地址周期发送共享端打洞报文，
// 直到该设备接入（stopReceiptPunch 关闭 done）、会话停止或连接码到期。
func (s *ShareSession) punchPeer(targets []*net.UDPAddr, done <-chan struct{}) {
	tick := time.NewTicker(sharePunchInterval)
	defer tick.Stop()
	for {
		for _, t := range targets {
			_, _ = s.uc.WriteToUDP(s.punchPkt, t)
		}
		select {
		case <-s.stop:
			return
		case <-done:
			return
		case <-tick.C:
		}
	}
}

func (s *ShareSession) stopReceiptPunch(fpHex string) {
	s.mu.Lock()
	ch := s.receiptDone[fpHex]
	if ch != nil {
		delete(s.receiptDone, fpHex)
	}
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (s *ShareSession) receiptSubmitted(fpHex string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.receipts[fpHex]
}
