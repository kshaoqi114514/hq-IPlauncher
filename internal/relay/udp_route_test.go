package relay

import "testing"

func TestUDPLocalPort(t *testing.T) {
	cases := []struct {
		name                   string
		remoteStart, remoteEnd int
		localPort, external    int
		want                   int
		ok                     bool
	}{
		{"单端口", 25565, 25565, 8080, 25565, 8080, true},
		{"范围首端口", 30000, 30003, 8080, 30000, 8080, true},
		{"范围末端口", 30000, 30003, 8080, 30003, 8083, true},
		{"低于范围", 30000, 30003, 8080, 29999, 0, false},
		{"高于范围", 30000, 30003, 8080, 30004, 0, false},
		{"本机端口越界", 30000, 30003, 65534, 30003, 0, false},
	}
	for _, tc := range cases {
		got, ok := udpLocalPort(tc.remoteStart, tc.remoteEnd, tc.localPort, tc.external)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("%s: udpLocalPort(%d,%d,%d,%d) = (%d,%v)，期望 (%d,%v)",
				tc.name, tc.remoteStart, tc.remoteEnd, tc.localPort, tc.external, got, ok, tc.want, tc.ok)
		}
	}
}
