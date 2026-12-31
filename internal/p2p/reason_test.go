package p2p

import (
	"errors"
	"fmt"
	"hqip/internal/proto"
	"strings"
	"testing"
)

// TestFailureReasonIncludesConcreteError 验证访问端失败提示附带底层具体原因，
// 不再只给“打洞失败”的笼统文案，方便用户与排障定位。
func TestFailureReasonIncludesConcreteError(t *testing.T) {
	a := &AccessSession{code: &proto.Code{}}
	err := fmt.Errorf("TCP 直连未成功（2 个候选均失败，最后错误：%w）",
		errors.New("dial tcp 10.0.0.1:25565: i/o timeout"))
	got := a.failureReason(err)
	if !strings.Contains(got, "最近错误") || !strings.Contains(got, "i/o timeout") {
		t.Fatalf("失败原因应包含具体底层错误，实际：%s", got)
	}
}
