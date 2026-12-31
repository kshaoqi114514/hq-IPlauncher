package relay

import (
	"hqip/internal/config"
	"testing"
	"time"
)

func TestServerLimitsWithDefaults(t *testing.T) {
	d := ServerLimits{}.WithDefaults()
	if d.MaxClients != config.DefaultMaxClients ||
		d.MaxPortsPerTunnel != config.DefaultMaxPortsPerTunnel ||
		d.MaxVisitorUDP != config.DefaultMaxVisitorUDP ||
		d.MaxVisitorTCP != config.DefaultMaxVisitorTCP ||
		d.UDPPacketsPerSec != config.DefaultUDPPacketsPerSec ||
		d.UDPBurst != config.DefaultUDPBurst {
		t.Fatalf("整型默认值不符：%+v", d)
	}
	if d.HandshakeTimeout != 10*time.Second || d.VisitorTimeout != 12*time.Second || d.VisitorIdle != 10*time.Minute {
		t.Fatalf("时长默认值不符：%+v", d)
	}
	// 越界值应收敛到安全区间：过大的收敛到上限，过小的收敛到下限。
	c := ServerLimits{
		MaxClients:       99999,
		MaxVisitorTCP:    99999999,
		VisitorTimeout:   time.Millisecond,
		VisitorIdle:      48 * time.Hour,
		MaxVisitorUDP:    -1,
		UDPPacketsPerSec: -10,
	}.WithDefaults()
	if c.MaxClients != 1024 || c.MaxVisitorTCP != 65536 || c.VisitorTimeout != time.Second || c.VisitorIdle != 24*time.Hour {
		t.Fatalf("越界值未按预期收敛：%+v", c)
	}
	if c.MaxVisitorUDP != config.DefaultMaxVisitorUDP || c.UDPPacketsPerSec != config.DefaultUDPPacketsPerSec {
		t.Fatalf("零/负值应回落默认值：%+v", c)
	}
}

func TestServerHistorySamplingCapsAtHistoryMax(t *testing.T) {
	srv, sess := newStatsTestServer(t)
	defer srv.Close()
	tb := &tunnelBinding{id: "t1", name: "t", sess: sess}
	tb.conns.Store(2)
	tb.bytesIn.Store(1000)
	tb.bytesOut.Store(500)
	srv.mu.Lock()
	sess.tunnels["t1"] = tb
	srv.mu.Unlock()

	for i := 0; i < historyMax+5; i++ {
		srv.recordHistory()
	}
	st := srv.Status()
	if len(st.History) != historyMax {
		t.Fatalf("历史采样应裁剪到 %d 条，实际 %d", historyMax, len(st.History))
	}
	last := st.History[len(st.History)-1]
	if last.Conns != 2 || last.BytesIn != 1000 || last.BytesOut != 500 || last.Clients != 1 {
		t.Fatalf("最新采样值异常：%+v", last)
	}
	if last.Time <= 0 {
		t.Fatalf("采样时间缺失：%+v", last)
	}
}

func TestClientHistorySamplingCapsAtHistoryMax(t *testing.T) {
	c := &Client{}
	c.status.Tunnels = []TunnelView{{ID: "t1"}}
	for i := 0; i < historyMax+5; i++ {
		c.applyStats(&message{Stats: []TunnelStat{{
			ID: "t1", Conns: 1, BytesIn: uint64(i+1) * 100, BytesOut: 50,
		}}})
	}
	st := c.Status()
	if len(st.History) != historyMax {
		t.Fatalf("客户端历史应裁剪到 %d 条，实际 %d", historyMax, len(st.History))
	}
	last := st.History[len(st.History)-1]
	if last.Conns != 1 || last.BytesIn != uint64(historyMax+5)*100 {
		t.Fatalf("客户端最新采样值异常：%+v", last)
	}
}

// TestNewServerHonorsLimits 验证 ServerConfig.Limits 会被补齐并生效（不启动监听）。
func TestNewServerHonorsLimits(t *testing.T) {
	srv, err := NewServer(ServerConfig{
		ListenHost:  "127.0.0.1",
		ControlPort: 17010,
		DataPort:    17012,
		PublicIP:    "127.0.0.1",
		PortStart:   20000,
		PortEnd:     20010,
		IdentityDir: t.TempDir(),
		Limits: ServerLimits{
			MaxClients:       2,
			MaxVisitorTCP:    3,
			VisitorIdle:      time.Minute,
			HandshakeTimeout: 3 * time.Second,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.lim.MaxClients != 2 || srv.lim.MaxVisitorTCP != 3 || srv.lim.VisitorIdle != time.Minute || srv.lim.HandshakeTimeout != 3*time.Second {
		t.Fatalf("自定义限制未生效：%+v", srv.lim)
	}
	if cap(srv.visitorSem) != 3 {
		t.Fatalf("访客并发信号量应按 MaxVisitorTCP 初始化：%d", cap(srv.visitorSem))
	}
	if srv.lim.VisitorTimeout != 12*time.Second {
		t.Fatalf("未指定字段应回退默认值：%v", srv.lim.VisitorTimeout)
	}
}

// TestLimitsFromConfigAndToConfigRoundTrip 验证配置秒级限制与运行时限制互转无损失。
func TestLimitsFromConfigAndToConfigRoundTrip(t *testing.T) {
	cfg := config.ServerLimits{
		MaxClients:          7,
		MaxPortsPerTunnel:   9,
		MaxVisitorUDP:       11,
		MaxVisitorTCP:       13,
		HandshakeTimeoutSec: 15,
		VisitorTimeoutSec:   17,
		VisitorIdleSec:      19,
		UDPPacketsPerSec:    21,
		UDPBurst:            23,
	}
	l := LimitsFromConfig(cfg)
	if l.MaxClients != 7 || l.HandshakeTimeout != 15*time.Second || l.VisitorIdle != 19*time.Second || l.UDPBurst != 23 {
		t.Fatalf("转换结果异常：%+v", l)
	}
	if got := l.ToConfig(); got != cfg {
		t.Fatalf("回转换结果不一致：%+v vs %+v", got, cfg)
	}
	// 默认配置往返同样一致（relay 侧补齐后的值应等于配置默认值）。
	if got := LimitsFromConfig(config.DefaultServerLimits()).WithDefaults().ToConfig(); got != config.DefaultServerLimits() {
		t.Fatalf("默认限制往返不一致：%+v", got)
	}
}
