package rudp

import "testing"

func FuzzParsePacket(f *testing.F) {
	f.Add(encodePacket(pktSYN, 0, 0, 0, 0, []byte("cookie")))
	f.Add(encodePacket(pktDATA, 1, 0, 0, 0, []byte("payload")))
	f.Add([]byte{})
	f.Add(make([]byte, HeaderLen))
	f.Add(make([]byte, HeaderLen+MaxPayload+1))
	f.Fuzz(func(t *testing.T, b []byte) {
		h, payload, err := parsePacket(b)
		if err != nil {
			return
		}
		if len(payload) > MaxPayload {
			t.Fatalf("载荷超过上限：%d", len(payload))
		}
		_ = h
	})
}
