// Package relay 实现公网 IP 中转模式：服务端部署在有公网 IP 的机器上，
// 客户端主动连接并登记隧道，访客无需安装任何程序即可访问。
package relay

// 控制通道消息类型。
const (
	msgHello      = "hello"
	msgWelcome    = "welcome"
	msgRegister   = "register"
	msgRegistered = "registered"
	msgOpen       = "open"
	// msgOpenFail 由客户端回报“这次 open 无法完成”（本地服务拨号失败等），
	// 服务端据此立即结束等待，不再白等 12 秒超时。
	msgOpenFail  = "openfail"
	msgDataHello = "datahello"
	msgStats     = "stats"
	msgPing      = "ping"
	msgPong      = "pong"
	msgError     = "error"
)

// 协议版本。
const ProtocolVersion = 1

// TunnelSpec 是客户端登记的一条隧道。
type TunnelSpec struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Proto       string `json:"proto"`
	LocalHost   string `json:"localHost"`
	LocalPort   int    `json:"localPort"`
	RemoteStart int    `json:"remoteStart"`
	RemoteEnd   int    `json:"remoteEnd"`
}

// PortMap 是服务端分配的一个外网端口及对应 UDP 标签。
type PortMap struct {
	External int    `json:"external"`
	Tag      uint32 `json:"tag"`
}

// TunnelResult 是服务端对一条隧道的分配结果。
type TunnelResult struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	RemoteStart int       `json:"remoteStart"`
	RemoteEnd   int       `json:"remoteEnd"`
	Ports       []PortMap `json:"ports"`
	Error       string    `json:"error,omitempty"`
}

// TunnelStat 是隧道的实时统计。
type TunnelStat struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	RemoteStart int    `json:"remoteStart"`
	RemoteEnd   int    `json:"remoteEnd"`
	Conns       int64  `json:"conns"`
	BytesIn     uint64 `json:"bytesIn"`
	BytesOut    uint64 `json:"bytesOut"`
}

// message 是控制通道唯一的 JSON 帧结构，按 Type 使用不同字段。
type message struct {
	Type        string         `json:"type"`
	Version     int            `json:"version,omitempty"`
	Token       string         `json:"token,omitempty"`
	Name        string         `json:"name,omitempty"`
	ClientID    string         `json:"clientID,omitempty"`
	FP          string         `json:"fp,omitempty"`
	PublicKey   string         `json:"publicKey,omitempty"`
	Nonce       string         `json:"nonce,omitempty"`
	PublicIP    string         `json:"publicIP,omitempty"`
	SessionID   uint64         `json:"sessionID,omitempty"`
	ServerKey   string         `json:"serverKey,omitempty"`
	ServerNonce string         `json:"serverNonce,omitempty"`
	DataPort    int            `json:"dataPort,omitempty"`
	ControlPort int            `json:"controlPort,omitempty"`
	Tunnels     []TunnelSpec   `json:"tunnels,omitempty"`
	Result      []TunnelResult `json:"result,omitempty"`
	Stats       []TunnelStat   `json:"stats,omitempty"`
	ReqID       string         `json:"reqID,omitempty"`
	TunnelID    string         `json:"tunnelID,omitempty"`
	Port        int            `json:"port,omitempty"`
	Error       string         `json:"error,omitempty"`
}
