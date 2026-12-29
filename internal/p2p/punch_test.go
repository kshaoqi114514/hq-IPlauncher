package p2p

import "testing"

func FuzzDecodePunch(f *testing.F) {
	key := macKey([]byte("0123456789abcdef0123456789abcdef"))
	m := &punchMsg{
		role:  roleAccess,
		id:    [9]byte{1, 2, 3, 4, 5, 6, 7, 8, 9},
		nonce: [8]byte{1, 2, 3},
		pub:   make([]byte, 32),
		fp:    [32]byte{9},
	}
	pkt, err := encodePunch(m, key)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(pkt)
	f.Add([]byte{})
	f.Add(make([]byte, punchLen))
	f.Add(make([]byte, punchLen+1))
	f.Fuzz(func(t *testing.T, b []byte) {
		msg, err := decodePunch(b, key, roleAccess)
		if err != nil {
			return
		}
		if msg.id == ([9]byte{}) {
			t.Fatal("零 ID 不应通过认证")
		}
		if len(msg.pub) != 32 {
			t.Fatalf("公钥长度异常：%d", len(msg.pub))
		}
	})
}
