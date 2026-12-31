package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultHasSampleTunnel(t *testing.T) {
	c := Default()
	if len(c.Tunnels) != 1 {
		t.Fatalf("expected 1 sample tunnel, got %d", len(c.Tunnels))
	}
	tn := c.Tunnels[0]
	if tn.Name != "示例隧道" || tn.Proto != "both" || tn.Port != 25565 {
		t.Fatalf("unexpected sample tunnel: %+v", tn)
	}
	if c.Mode != "p2p" || c.P2PRole != "share" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestParseNormalizes(t *testing.T) {
	in := []byte(`{
		"version":1,
		"theme":"neon",
		"accent":"pink",
		"mode":"unknown",
		"p2pRole":"x",
		"sharePort":0,
		"stun":["stun.example.com:3478","bad"],
		"server":{"controlPort":10,"dataPort":7000,"portStart":300,"portEnd":200},
		"tunnels":[
			{"name":"a","proto":"TCP","portMode":"single","port":25565},
			{"name":"bad","proto":"tcp","portMode":"single","port":0},
			{"name":"range","proto":"both","portMode":"range","portStart":30000,"portEnd":30010,"remoteStart":40000,"remoteEnd":40010}
		]
	}`)
	c, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if c.Theme != "dark" || c.Accent != "indigo" || c.Mode != "p2p" || c.P2PRole != "share" {
		t.Fatalf("normalize failed: %+v", c)
	}
	if c.SharePort != 25565 {
		t.Fatalf("share port not normalized: %d", c.SharePort)
	}
	if len(c.STUN) != 1 || c.STUN[0] != "stun.example.com:3478" {
		t.Fatalf("stun filter failed: %+v", c.STUN)
	}
	if len(c.Tunnels) != 2 {
		t.Fatalf("expected 2 valid tunnels, got %d: %+v", len(c.Tunnels), c.Tunnels)
	}
	if c.Tunnels[0].Proto != "tcp" {
		t.Fatalf("proto not normalized: %s", c.Tunnels[0].Proto)
	}
	if c.Server.ControlPort != 7000 || c.Server.PortStart != 200 || c.Server.PortEnd != 300 {
		t.Fatalf("server normalize failed: %+v", c.Server)
	}
}

func TestTunnelNormalizeRange(t *testing.T) {
	tn := Tunnel{Name: "x", Proto: "both", PortMode: "range", PortStart: 100, PortEnd: 50}
	if err := tn.Normalize(); err == nil {
		t.Fatal("expected range error")
	}
	tn = Tunnel{Name: "x", Proto: "both", PortMode: "range", PortStart: 30000, PortEnd: 30002}
	if err := tn.Normalize(); err != nil {
		t.Fatal(err)
	}
	if tn.RemoteStart != 30000 || tn.RemoteEnd != 30002 {
		t.Fatalf("remote range default failed: %+v", tn)
	}
}

func TestSaveLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := Default()
	if err := c.SaveFile(path); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err == nil && st.Size() == 0 {
		t.Fatal("empty config file")
	}
	got, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tunnels) != 1 || got.Tunnels[0].Name != "示例隧道" {
		t.Fatalf("unexpected loaded config: %+v", got)
	}
}

func FuzzParseConfig(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"tunnels":[{"name":"a","proto":"tcp","port":25565}]}`))
	f.Add([]byte(`null`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := Parse(data)
		if err == nil && c == nil {
			t.Fatal("nil config with nil error")
		}
	})
}

func TestTunnelIDValidation(t *testing.T) {
	bad := Tunnel{ID: "../evil id", Name: "x", Proto: "tcp", PortMode: "single", Port: 25565}
	if err := bad.Normalize(); err == nil {
		t.Fatal("非法隧道 ID 应被拒绝")
	}
	ok := Tunnel{ID: "Valid_id-123", Name: "x", Proto: "tcp", PortMode: "single", Port: 25565}
	if err := ok.Normalize(); err != nil {
		t.Fatalf("合法隧道 ID 被误拒：%v", err)
	}
	// 配置解析时非法 ID 的隧道应被丢弃而不是保留
	c, err := Parse([]byte(`{"tunnels":[{"id":"a b/c","name":"bad","proto":"tcp","port":25565},{"id":"good-1","name":"ok","proto":"tcp","port":25565}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tunnels) != 1 || c.Tunnels[0].ID != "good-1" {
		t.Fatalf("非法 ID 隧道未被过滤：%+v", c.Tunnels)
	}
}

func TestTunnelNormalizeRejectsInvalidLocalHost(t *testing.T) {
	bad := Tunnel{ID: "bad-host", Name: "x", Proto: "tcp", PortMode: "single", Port: 25565, LocalHost: "a..b"}
	if err := bad.Normalize(); err == nil {
		t.Fatal("非法本机地址应返回错误而不是静默改写")
	}
	if bad.LocalHost != "a..b" {
		t.Fatalf("校验失败时不应改动原始值：%q", bad.LocalHost)
	}
	empty := Tunnel{ID: "empty-host", Name: "x", Proto: "tcp", PortMode: "single", Port: 25565}
	if err := empty.Normalize(); err != nil {
		t.Fatalf("空本机地址应回填回环地址：%v", err)
	}
	if empty.LocalHost != "127.0.0.1" {
		t.Fatalf("空本机地址应回填 127.0.0.1，实际 %q", empty.LocalHost)
	}
	c, err := Parse([]byte(`{"tunnels":[{"id":"bad-host","name":"bad","proto":"tcp","port":25565,"localHost":"-foo"},{"id":"ok-host","name":"ok","proto":"tcp","port":25565,"localHost":"192.168.1.5"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tunnels) != 1 || c.Tunnels[0].ID != "ok-host" || c.Tunnels[0].LocalHost != "192.168.1.5" {
		t.Fatalf("非法本机地址的隧道应被丢弃：%+v", c.Tunnels)
	}
}

func TestServerLimitsConfigDefaultsAndNormalize(t *testing.T) {
	c := Default()
	if c.Server.MaxClients != DefaultMaxClients || c.Server.VisitorIdleSec != DefaultVisitorIdleSec ||
		c.Server.UDPPacketsPerSec != DefaultUDPPacketsPerSec {
		t.Fatalf("默认配置应写入运行限制默认值：%+v", c.Server)
	}
	p, err := Parse([]byte(`{"server":{"maxClients":99999,"maxPortsPerTunnel":0,"visitorIdleSec":5,"udpBurst":-3,"listenHost":"-bad"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Server.MaxClients != 1024 {
		t.Fatalf("MaxClients 应收敛到上限 1024，实际 %d", p.Server.MaxClients)
	}
	if p.Server.MaxPortsPerTunnel != DefaultMaxPortsPerTunnel {
		t.Fatalf("0 值应回落默认值，实际 %d", p.Server.MaxPortsPerTunnel)
	}
	if p.Server.VisitorIdleSec != 10 {
		t.Fatalf("visitorIdleSec 应收敛到下限 10，实际 %d", p.Server.VisitorIdleSec)
	}
	if p.Server.UDPBurst != DefaultUDPBurst {
		t.Fatalf("负值应回落默认值，实际 %d", p.Server.UDPBurst)
	}
	if p.Server.ListenHost != "0.0.0.0" {
		t.Fatalf("非法监听地址应回落 0.0.0.0，实际 %q", p.Server.ListenHost)
	}
}

func TestServerLimitSpecsConsistency(t *testing.T) {
	specs := ServerLimitSpecs()
	if len(specs) != 9 {
		t.Fatalf("期望 9 项限制规格，实际 %d", len(specs))
	}
	def := DefaultServerLimits()
	vals := def.Values()
	seen := map[string]bool{}
	for _, sp := range specs {
		if seen[sp.Key] {
			t.Fatalf("限制键重复：%s", sp.Key)
		}
		seen[sp.Key] = true
		if sp.Default < sp.Min || sp.Default > sp.Max {
			t.Fatalf("%s 默认值 %d 不在 [%d,%d] 内", sp.Key, sp.Default, sp.Min, sp.Max)
		}
		if vals[sp.Key] != sp.Default {
			t.Fatalf("%s 规格默认值 %d 与 DefaultServerLimits %d 不一致", sp.Key, sp.Default, vals[sp.Key])
		}
		if sp.Label == "" {
			t.Fatalf("%s 缺少中文名称", sp.Key)
		}
	}
	if len(vals) != len(specs) {
		t.Fatalf("Values 数量与规格不一致：%d vs %d", len(vals), len(specs))
	}
	// 返回副本：修改不应污染内部规格表。
	specs[0].Default = -1
	if ServerLimitSpecs()[0].Default == -1 {
		t.Fatal("ServerLimitSpecs 应返回副本")
	}
	// 新增键读写接口
	var l ServerLimits
	if l.SetLimit("maxClients", 7) != true {
		t.Fatal("SetLimit 合法键应成功")
	}
	if v, ok := l.GetLimit("maxClients"); !ok || v != 7 {
		t.Fatalf("GetLimit 结果异常：%d %v", v, ok)
	}
	if l.SetLimit("nope", 1) || func() bool { _, ok := l.GetLimit("nope"); return ok }() {
		t.Fatal("未知键应返回 false")
	}
}

func TestServerLimitsValidateAndNormalize(t *testing.T) {
	// 全为默认值时应通过严格校验。
	if err := DefaultServerLimits().Validate(); err != nil {
		t.Fatalf("默认限制应通过校验：%v", err)
	}
	// 0 值属于未填写，严格校验应报错（配置加载走 Normalize 而不是 Validate）。
	if err := (ServerLimits{}).Validate(); err == nil {
		t.Fatal("全 0 限制不应通过严格校验")
	}
	bad := DefaultServerLimits()
	bad.MaxClients = 1025
	if err := bad.Validate(); err == nil {
		t.Fatal("超出上限应校验失败")
	}
	bad = DefaultServerLimits()
	bad.VisitorIdleSec = 5
	if err := bad.Validate(); err == nil {
		t.Fatal("低于下限应校验失败")
	}
	// Normalize：0/负值回落默认、越界收敛。
	n := (ServerLimits{MaxClients: 0, VisitorIdleSec: 5, MaxVisitorTCP: -3, UDPBurst: 99999999}).Normalize()
	if n.MaxClients != DefaultMaxClients || n.MaxVisitorTCP != DefaultMaxVisitorTCP {
		t.Fatalf("零/负值应回落默认：%+v", n)
	}
	if n.VisitorIdleSec != 10 || n.UDPBurst != 1000000 {
		t.Fatalf("越界值应收敛：%+v", n)
	}
}

func TestServerSettingsJSONFlattensLimits(t *testing.T) {
	c := Default()
	b, err := json.Marshal(c.Server)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, nested := m["ServerLimits"]; nested {
		t.Fatalf("运行限制应平铺在 server 节点下，而不是嵌套：%s", string(b))
	}
	if got, ok := m["maxClients"].(float64); !ok || int(got) != DefaultMaxClients {
		t.Fatalf("JSON 中缺少 maxClients 或值不符：%s", string(b))
	}
	// 解析端也接受平铺字段。
	parsed, err := Parse([]byte(`{"server":{"maxClients":4,"udpBurst":99}}`))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Server.MaxClients != 4 || parsed.Server.UDPBurst != 99 {
		t.Fatalf("解析平铺限制字段失败：%+v", parsed.Server)
	}
}
