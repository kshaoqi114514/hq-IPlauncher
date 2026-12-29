package app

import (
	"strings"
	"testing"
	"testing/fstest"

	"hqip/internal/p2p"
)

// TestBadAccessCodeSetsErrorPhase 坏连接码被同步拒绝后，p2p.phase 不能停留在 connecting，
// 必须转为 error 并带上原因（界面顶栏与 P2P 面板都依赖它）。
func TestBadAccessCodeSetsErrorPhase(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", tmp)

	a, err := New(fstest.MapFS{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer a.Close()

	err = a.startAccess("HQ1-这不是合法的连接码内容", 45678)
	if err == nil {
		t.Fatal("坏连接码应被拒绝")
	}
	st := a.State()
	if st.P2P.Phase != p2p.PhaseError {
		t.Fatalf("坏码被拒后 p2p.phase 应转为 error，实际：%q message=%q", st.P2P.Phase, st.P2P.Message)
	}
	if !strings.Contains(st.P2P.Error, "连接码") {
		t.Fatalf("p2p.error 应包含失败原因，实际：%q", st.P2P.Error)
	}
	if st.Error == "" {
		t.Fatal("顶层 error 应有值")
	}
	if st.ActiveMode != "" || st.Running || st.Busy {
		t.Fatalf("失败后不应残留运行状态：active=%q running=%v busy=%v", st.ActiveMode, st.Running, st.Busy)
	}
}
