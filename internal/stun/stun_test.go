package stun

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestParseXorMapped(t *testing.T) {
	var txid [12]byte
	for i := range txid {
		txid[i] = byte(i + 1)
	}
	b := make([]byte, 20)
	binary.BigEndian.PutUint16(b[0:], 0x0101)
	binary.BigEndian.PutUint16(b[2:], 12)
	binary.BigEndian.PutUint32(b[4:], magicCookie)
	copy(b[8:20], txid[:])

	attr := make([]byte, 12)
	binary.BigEndian.PutUint16(attr[0:], attrXorMappedAddress)
	binary.BigEndian.PutUint16(attr[2:], 8)
	attr[4] = 0
	attr[5] = 0x01
	binary.BigEndian.PutUint16(attr[6:], 54321^uint16(magicCookie>>16))
	ip := netip.MustParseAddr("203.0.113.7").As4()
	cookie := []byte{0x21, 0x12, 0xA4, 0x42}
	for i := 0; i < 4; i++ {
		attr[8+i] = ip[i] ^ cookie[i]
	}
	msg := append(b, attr...)
	got, err := ParseResponse(msg)
	if err != nil {
		t.Fatal(err)
	}
	want := netip.MustParseAddrPort("203.0.113.7:54321")
	if got != want {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	cases := [][]byte{
		nil,
		make([]byte, 5),
		make([]byte, 20),
		func() []byte {
			b := make([]byte, 20)
			binary.BigEndian.PutUint16(b[0:], 0x0101)
			binary.BigEndian.PutUint32(b[4:], magicCookie)
			binary.BigEndian.PutUint16(b[2:], 999)
			return b
		}(),
		// 属性长度合法但缺少 4 字节填充，旧实现会越界 panic
		func() []byte {
			b := make([]byte, 20+5)
			binary.BigEndian.PutUint16(b[0:], 0x0101)
			binary.BigEndian.PutUint16(b[2:], 5)
			binary.BigEndian.PutUint32(b[4:], magicCookie)
			binary.BigEndian.PutUint16(b[20:], attrMappedAddress)
			binary.BigEndian.PutUint16(b[22:], 1)
			b[24] = 0
			return b
		}(),
	}
	for i, c := range cases {
		if _, err := ParseResponse(c); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}
}

func FuzzParseResponse(f *testing.F) {
	valid := make([]byte, 20+12)
	binary.BigEndian.PutUint16(valid[0:], 0x0101)
	binary.BigEndian.PutUint16(valid[2:], 12)
	binary.BigEndian.PutUint32(valid[4:], magicCookie)
	binary.BigEndian.PutUint16(valid[20:], attrXorMappedAddress)
	binary.BigEndian.PutUint16(valid[22:], 8)
	valid[24] = 0
	valid[25] = 1
	f.Add(valid)
	f.Add([]byte{})
	f.Add(make([]byte, 20))
	f.Add(valid[:25])
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = ParseResponse(b)
	})
}
