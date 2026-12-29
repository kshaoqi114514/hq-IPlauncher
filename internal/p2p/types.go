package p2p

import (
	"crypto/rand"
	"errors"
	"net"
	"sync"
	"time"

	"hqip/internal/aeadchan"
	"hqip/internal/logx"
	"hqip/internal/mux"
	"hqip/internal/proto"
	"hqip/internal/tlsutil"
)

// Phase 是 P2P 会话阶段。
type Phase string

const (
	// PhasePreparing 正在探测 NAT 与收集候选地址。
	PhasePreparing Phase = "preparing"
	// PhaseWaiting 已生成连接码，等待对端连接。
	PhaseWaiting Phase = "waiting"
	// PhaseConnecting 访问端正在打洞。
	PhaseConnecting Phase = "connecting"
	// PhaseAwaitReceipt 访问端直连未成功，已生成回执码，等待共享端按回执码反向打洞。
	PhaseAwaitReceipt Phase = "await_receipt"
	// PhaseConnected 隧道已建立。
	PhaseConnected Phase = "connected"
	// PhaseStopped 已停止。
	PhaseStopped Phase = "stopped"
	// PhaseError 失败。
	PhaseError Phase = "error"
)

// Status 是 P2P 会话对外的状态快照。
type Status struct {
	Phase      Phase  `json:"phase"`
	Code       string `json:"code"`
	NATKind    string `json:"natKind"`
	NATLabel   string `json:"natLabel"`
	PublicAddr string `json:"publicAddr"`
	PeerNAT    string `json:"peerNAT"`
	Path       string `json:"path"`
	SAS        string `json:"sas"`
	Rounds     int    `json:"rounds"`
	Message    string `json:"message"`
	Error      string `json:"error"`
	// Receipt 仅在访问端进入 PhaseAwaitReceipt 后非空：需回传给共享端的回执码（HQ2-）。
	Receipt    string   `json:"receipt,omitempty"`
	Candidates []string `json:"candidates"`
	PeerAddr   string   `json:"peerAddr"`
	CodeUsed   bool     `json:"codeUsed"`
	ExpiresAt  int64    `json:"expiresAt"`
	UPnP       bool     `json:"upnp"`
}

// ShareConfig 是共享端配置。
type ShareConfig struct {
	LocalHost string
	LocalPort int
	Proto     string
	STUN      []string
	Logger    *logx.Logger
	OnUpdate  func(Status)
}

// AccessConfig 是访问端配置。
type AccessConfig struct {
	Code       string
	ListenHost string
	ListenPort int
	STUN       []string
	Logger     *logx.Logger
	OnUpdate   func(Status)
}

var (
	// ErrStopped 表示会话被用户停止。
	ErrStopped = errors.New("会话已停止")
	// ErrCodeUsed 表示连接码已被使用。
	ErrCodeUsed = errors.New("连接码已被使用")
	// ErrFingerprintMismatch 表示共享端的证书指纹与连接码里固定的指纹不一致：
	// 连接码可能被篡改，或对方已重新生成过连接码。
	ErrFingerprintMismatch = errors.New("连接码证书指纹与共享端不一致")
	// ErrNoPath 表示所有打洞策略均失败。
	ErrNoPath       = errors.New("所有直连策略均失败")
	errDgramTimeout = errors.New("数据报接收超时")
	// ErrReceiptTimeout 表示回执打洞等待超时（连接码已失效仍未收到共享端按回执发起的打洞）。
	ErrReceiptTimeout = errors.New("回执打洞等待超时")
)

// ShareSession 是共享端会话。
type ShareSession struct {
	cfg ShareConfig
	g   *gathered
	id  *tlsutil.Identity
	kp  *aeadchan.KeyPair

	code   *proto.Code
	codeID [9]byte
	psk    []byte
	mac    []byte

	// punchPkt / punchNonce 是本会话固定的共享端打洞报文与 nonce。
	// 同一会话内固定不变：无论访问端收到的是对打洞报文的应答，还是共享端按
	// 回执码主动发出的打洞报文，双方派生的数据报密钥都保持一致。
	punchPkt   []byte
	punchNonce [8]byte

	mu     sync.Mutex
	status Status
	// receiptApplied / peerFP 记录是否已接受访问端回执码，以及回执声明的访问端证书指纹。
	receiptApplied bool
	peerFP         [32]byte

	settleOnce sync.Once
	stop       chan struct{}
	stopOnce   sync.Once
	done       chan struct{}
	settled    chan struct{}
	watchdog   *time.Timer

	ln net.Listener
	uc *net.UDPConn
	mc *mux.Conn
}

// AccessSession 是访问端会话。
type AccessSession struct {
	cfg    AccessConfig
	id     *tlsutil.Identity
	code   *proto.Code
	codeID [9]byte
	psk    []byte
	mac    []byte
	pin    [32]byte

	mu     sync.Mutex
	status Status

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}

	tcpLn net.Listener
	udpLn *net.UDPConn
	mc    *mux.Conn
}

// randRead 填充随机字节。
func randRead(b []byte) (int, error) { return rand.Read(b) }

func (s *ShareSession) setStatus(f func(*Status)) {
	s.mu.Lock()
	f(&s.status)
	st := s.status
	s.mu.Unlock()
	if s.cfg.OnUpdate != nil {
		s.cfg.OnUpdate(st)
	}
}

// Status 返回当前状态。
func (s *ShareSession) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *ShareSession) logf(format string, args ...any) {
	if s.cfg.Logger != nil {
		s.cfg.Logger.Infof(format, args...)
	}
}

func (s *ShareSession) logError(format string, args ...any) {
	if s.cfg.Logger != nil {
		s.cfg.Logger.Errorf(format, args...)
	}
}

func (a *AccessSession) setStatus(f func(*Status)) {
	a.mu.Lock()
	f(&a.status)
	st := a.status
	a.mu.Unlock()
	if a.cfg.OnUpdate != nil {
		a.cfg.OnUpdate(st)
	}
}

// Status 返回当前状态。
func (a *AccessSession) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

func (a *AccessSession) logf(format string, args ...any) {
	if a.cfg.Logger != nil {
		a.cfg.Logger.Infof(format, args...)
	}
}

func (a *AccessSession) logError(format string, args ...any) {
	if a.cfg.Logger != nil {
		a.cfg.Logger.Errorf(format, args...)
	}
}

// Code 返回共享端生成的连接码。
func (s *ShareSession) Code() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.Code
}

// Done 在会话结束时关闭。
func (s *ShareSession) Done() <-chan struct{} { return s.done }

// Done 在会话结束时关闭。
func (a *AccessSession) Done() <-chan struct{} { return a.done }
