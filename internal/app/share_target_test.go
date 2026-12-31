package app

import (
	"hqip/internal/config"
	"reflect"
	"testing"
)

// TestResolveShareTargetDoesNotMutateTunnelPreset 验证共享端解析目标地址只读配置：
// 选择隧道预设时取该隧道地址，未选预设时回退上次分享主机/回环地址，且不修改隧道预设。
func TestResolveShareTargetDoesNotMutateTunnelPreset(t *testing.T) {
	a := &App{cfg: config.Default()}
	a.cfg.Tunnels = []config.Tunnel{{
		ID: "preset-1", Name: "预设", Proto: "tcp", PortMode: "single",
		Port: 25565, PortStart: 25565, PortEnd: 25565, LocalHost: "10.0.0.9",
	}}
	before := a.cfg.Tunnels[0]
	host, err := a.resolveShareTargetLocked("preset-1")
	if err != nil || host != "10.0.0.9" {
		t.Fatalf("选择预设应使用隧道本机地址，实际 host=%q err=%v", host, err)
	}
	host, err = a.resolveShareTargetLocked("")
	if err != nil || host != a.cfg.ShareHost {
		t.Fatalf("未选预设应回退 ShareHost，实际 host=%q err=%v", host, err)
	}
	if _, err := a.resolveShareTargetLocked("missing"); err == nil {
		t.Fatal("不存在的隧道 ID 应报错")
	}
	if !reflect.DeepEqual(a.cfg.Tunnels[0], before) {
		t.Fatalf("解析共享目标不应修改隧道预设：%+v → %+v", before, a.cfg.Tunnels[0])
	}
}
