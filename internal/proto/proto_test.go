package proto

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func validCode(t *testing.T) *Code {
	t.Helper()
	psk := make([]byte, 32)
	for i := range psk {
		psk[i] = byte(i + 1)
	}
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c := &Code{
		V:     CodeVersion,
		ID:    id,
		Proto: "both",
		Port:  25565,
		NAT:   "NAT3",
		Cand: []Candidate{
			{Net: "tcp", Kind: "lan", Addr: "192.168.1.10:25565"},
			{Net: "udp", Kind: "wan", Addr: "1.2.3.4:40000"},
			{Net: "tcp", Kind: "ipv6", Addr: "[2408:8207::1]:25565"},
		},
		PSK: base64.RawURLEncoding.EncodeToString(psk),
		FP:  strings.Repeat("ab", 32),
		IAT: now.Unix(),
		EXP: now.Add(CodeTTL).Unix(),
	}
	return c
}

func TestCodeRoundTrip(t *testing.T) {
	c := validCode(t)
	s, err := c.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !strings.HasPrefix(s, CodePrefix) {
		t.Fatalf("missing prefix: %s", s)
	}
	got, err := DecodeCode(s)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != c.ID || got.Port != c.Port || len(got.Cand) != len(c.Cand) {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if err := got.CheckFresh(time.Now()); err != nil {
		t.Fatalf("fresh: %v", err)
	}
	psk, err := got.PinnedPSK()
	if err != nil || len(psk) != 32 {
		t.Fatalf("psk: %v", err)
	}
}

func TestDecodeToleratesWhitespace(t *testing.T) {
	c := validCode(t)
	s, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(s) < 24 {
		t.Fatalf("code too short: %q", s)
	}
	broken := s[:20] + "\n  " + s[20:]
	if _, err := DecodeCode(broken); err != nil {
		t.Fatalf("whitespace should be tolerated: %v", err)
	}
}

func TestDecodeRejects(t *testing.T) {
	valid := validCode(t)
	s, err := valid.Encode()
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{
		"",
		"hello",
		"HQ1-",
		"HQ1-!!!!",
		s[:len(s)-4],
	}
	for _, in := range cases {
		if _, err := DecodeCode(in); err == nil {
			t.Fatalf("expected error for %q", in)
		}
	}
}

func TestCodeExpired(t *testing.T) {
	c := validCode(t)
	c.EXP = time.Now().Add(-time.Minute).Unix()
	if err := c.CheckFresh(time.Now()); err == nil {
		t.Fatal("expected expired error")
	}
}

func TestCodeValidation(t *testing.T) {
	base := validCode(t)
	muts := []func(*Code){
		func(c *Code) { c.Port = 0 },
		func(c *Code) { c.Port = 70000 },
		func(c *Code) { c.Proto = "sctp" },
		func(c *Code) { c.NAT = "NAT9" },
		func(c *Code) { c.PSK = "short" },
		func(c *Code) { c.FP = "xyz" },
		func(c *Code) { c.Cand = nil },
		func(c *Code) { c.Cand[0].Addr = "bad-addr" },
		func(c *Code) { c.Cand[0].Kind = "moon" },
		func(c *Code) {
			for i := 0; i < MaxCandidates; i++ {
				c.Cand = append(c.Cand, Candidate{Net: "tcp", Kind: "lan", Addr: "1.1.1.1:1"})
			}
		},
		func(c *Code) { c.EXP = c.IAT + 3600 },
		func(c *Code) { c.V = 99 },
	}
	for i, mut := range muts {
		c := *base
		c.Cand = append([]Candidate(nil), base.Cand...)
		mut(&c)
		if err := c.Validate(); err == nil {
			t.Fatalf("mutation %d should fail validation", i)
		}
	}
}

func TestReadWriteJSONFrame(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteJSON(&buf, map[string]string{"type": "hello"}); err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	if err := ReadJSON(&buf, &out); err != nil {
		t.Fatal(err)
	}
	if out["type"] != "hello" {
		t.Fatalf("unexpected %v", out)
	}
}

func TestReadJSONTooLarge(t *testing.T) {
	hdr := []byte{0xff, 0xff, 0xff, 0xff}
	if err := ReadJSON(bytes.NewReader(hdr), &map[string]any{}); err == nil {
		t.Fatal("expected size error")
	}
}

func FuzzDecodeCode(f *testing.F) {
	c := validCode(&testing.T{})
	s, _ := c.Encode()
	f.Add(s)
	f.Add("")
	f.Add("HQ1-")
	f.Add("HQ1-AAAA")
	f.Add("HQ1-" + base64.RawURLEncoding.EncodeToString([]byte(`{"v":1}`)))
	f.Fuzz(func(t *testing.T, in string) {
		code, err := DecodeCode(in)
		if err == nil {
			if err := code.Validate(); err != nil {
				t.Fatalf("decoded code failed validation: %v", err)
			}
		}
	})
}

func FuzzReadJSON(f *testing.F) {
	f.Add([]byte{0, 0, 0, 2, '{', '}'})
	f.Add([]byte{0, 0, 0, 0})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		var v map[string]any
		_ = ReadJSON(bytes.NewReader(data), &v)
	})
}
