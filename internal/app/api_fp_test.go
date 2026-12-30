package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"hqip/internal/config"
	"hqip/internal/relay"
)

// TestSetClientPersistsServerFingerprint 首次观察到服务端证书指纹后必须落盘固定（TOFU 闭环）：
// 后续启动以该指纹作为 pin 校验，且已固定后不会被另一个指纹覆盖。
func TestSetClientPersistsServerFingerprint(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", tmp)

	a, err := New(fstest.MapFS{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer a.Close()

	// 非法指纹不应写入配置
	a.setClient(relay.ClientStatus{Phase: "connected", ServerFP: "not-a-hex-fp"})
	if a.cfg.RelayServerFP != "" {
		t.Fatalf("非法指纹不应被持久化：%q", a.cfg.RelayServerFP)
	}

	a.cfg.RelayServer = "relay.example.com"
	fp := strings.Repeat("ab", 32)
	a.setClient(relay.ClientStatus{Phase: "connected", ServerFP: fp})
	if a.cfg.RelayServerFP != fp {
		t.Fatalf("首次指纹未写入内存配置：%q", a.cfg.RelayServerFP)
	}
	raw, err := os.ReadFile(a.cfgPath)
	if err != nil {
		t.Fatalf("读取配置文件失败：%v", err)
	}
	var saved config.Config
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("解析配置文件失败：%v", err)
	}
	if saved.RelayServerFP != fp {
		t.Fatalf("指纹未落盘：%q", saved.RelayServerFP)
	}

	// 已固定后其他指纹不得覆盖（防劫持后静默改写 pin）
	other := strings.Repeat("cd", 32)
	a.setClient(relay.ClientStatus{Phase: "connected", ServerFP: other})
	if a.cfg.RelayServerFP != fp {
		t.Fatalf("已固定指纹被覆盖：%q", a.cfg.RelayServerFP)
	}
	if st := a.State(); st.RelayServerFP != fp {
		t.Fatalf("State 未透出已保存指纹：%q", st.RelayServerFP)
	}
}
