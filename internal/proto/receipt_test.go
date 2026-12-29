package proto

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validReceipt(t *testing.T) (*Receipt, []byte) {
	t.Helper()
	psk := make([]byte, 32)
	for i := range psk {
		psk[i] = byte(255 - i)
	}
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	return &Receipt{
		V:   ReceiptVersion,
		ID:  id,
		NAT: "NAT3",
		Cand: []Candidate{
			{Net: "udp", Kind: "wan", Addr: "123.55.102.84:49942"},
			{Net: "udp", Kind: "lan", Addr: "192.168.31.182:49942"},
		},
		FP:  strings.Repeat("cd", 32),
		IAT: now.Unix(),
		EXP: now.Add(ReceiptTTL).Unix(),
	}, psk
}

func TestReceiptRoundTrip(t *testing.T) {
	r, psk := validReceipt(t)
	s, err := r.Encode(psk)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !strings.HasPrefix(s, ReceiptPrefix) {
		t.Fatalf("missing prefix: %s", s)
	}
	got, err := DecodeReceipt(s, psk)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != r.ID || got.NAT != r.NAT || len(got.Cand) != len(r.Cand) || got.FP != r.FP {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if err := got.CheckFresh(time.Now()); err != nil {
		t.Fatalf("fresh: %v", err)
	}
	fp, err := got.Fingerprint()
	if err != nil || len(fp) != 32 {
		t.Fatalf("fingerprint: %v", err)
	}
}

func TestReceiptToleratesWhitespace(t *testing.T) {
	r, psk := validReceipt(t)
	s, err := r.Encode(psk)
	if err != nil {
		t.Fatal(err)
	}
	broken := s[:10] + "\n\t " + s[10:]
	if _, err := DecodeReceipt(broken, psk); err != nil {
		t.Fatalf("whitespace should be tolerated: %v", err)
	}
}

func TestReceiptRejectsTamper(t *testing.T) {
	r, psk := validReceipt(t)
	s, err := r.Encode(psk)
	if err != nil {
		t.Fatal(err)
	}
	// 用另一把 PSK 解签必须失败
	other := make([]byte, 32)
	if _, err := DecodeReceipt(s, other); err == nil {
		t.Fatal("wrong psk should be rejected")
	}
	// 篡改明文里的候选地址但不重算签名，认证必须失败
	raw, err := base64.RawURLEncoding.DecodeString(s[len(ReceiptPrefix):])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["cand"] = []map[string]string{{"n": "udp", "k": "wan", "a": "203.0.113.9:1234"}}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	forged := ReceiptPrefix + base64.RawURLEncoding.EncodeToString(body)
	if _, err := DecodeReceipt(forged, psk); err == nil {
		t.Fatal("tampered receipt should be rejected by HMAC")
	}
}

func TestReceiptRejectsBadInput(t *testing.T) {
	r, psk := validReceipt(t)
	s, err := r.Encode(psk)
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{
		"",
		"hello",
		"HQ2-",
		"HQ2-!!!!",
		s[:len(s)-4],
		strings.Replace(s, "HQ2-", "HQ1-", 1),
	}
	for _, in := range cases {
		if _, err := DecodeReceipt(in, psk); err == nil {
			t.Fatalf("expected error for %q", in)
		}
	}
}

func TestReceiptValidation(t *testing.T) {
	base, _ := validReceipt(t)
	muts := []func(*Receipt){
		func(r *Receipt) { r.V = 99 },
		func(r *Receipt) { r.ID = "short" },
		func(r *Receipt) { r.ID = "!!!!!!!!!!!!" },
		func(r *Receipt) { r.NAT = "NAT9" },
		func(r *Receipt) { r.Cand = nil },
		func(r *Receipt) { r.Cand[0].Net = "tcp" },
		func(r *Receipt) { r.Cand[0].Kind = "upnp" },
		func(r *Receipt) { r.Cand[0].Addr = "bad-addr" },
		func(r *Receipt) { r.FP = "xyz" },
		func(r *Receipt) { r.EXP = r.IAT + 3600 },
		func(r *Receipt) { r.EXP = r.IAT },
		func(r *Receipt) {
			for i := 0; i < MaxReceiptCandidates; i++ {
				r.Cand = append(r.Cand, Candidate{Net: "udp", Kind: "lan", Addr: "1.1.1.1:1"})
			}
		},
	}
	for i, mut := range muts {
		r := *base
		r.Cand = append([]Candidate(nil), base.Cand...)
		mut(&r)
		if err := r.Validate(); err == nil {
			t.Fatalf("mutation %d should fail validation", i)
		}
	}
}

func TestReceiptExpired(t *testing.T) {
	r, _ := validReceipt(t)
	r.EXP = time.Now().Add(-time.Minute).Unix()
	r.IAT = r.EXP - 60
	if err := r.CheckFresh(time.Now()); err == nil {
		t.Fatal("expected expired error")
	}
}

func FuzzDecodeReceipt(f *testing.F) {
	r, psk := validReceipt(&testing.T{})
	s, _ := r.Encode(psk)
	f.Add(s)
	f.Add("")
	f.Add("HQ2-")
	f.Add("HQ2-AAAA")
	f.Fuzz(func(t *testing.T, in string) {
		got, err := DecodeReceipt(in, psk)
		if err == nil {
			if err := got.Validate(); err != nil {
				t.Fatalf("decoded receipt failed validation: %v", err)
			}
		}
	})
}
