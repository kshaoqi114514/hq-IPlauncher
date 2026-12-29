package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultHasSampleTunnel(t *testing.T) {
	c := Default()
	if len(c.Tunnels) != 1 {
		t.Fatalf("expected 1 sample tunnel, got %d", len(c.Tunnels))
	}
	tn := c.Tunnels[0]
	if tn.Name != "示例隧道" || tn.Proto != "both" || tn.Port != 25565 {
		t.Fatalf("unexpected sample tunnel: %+v", tn)
	}
	if c.Mode != "p2p" || c.P2PRole != "share" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestParseNormalizes(t *testing.T) {
	in := []byte(`{
		"version":1,
		"theme":"neon",
		"accent":"pink",
		"mode":"unknown",
		"p2pRole":"x",
		"sharePort":0,
		"stun":["stun.example.com:3478","bad"],
		"server":{"controlPort":10,"dataPort":7000,"portStart":300,"portEnd":200},
		"tunnels":[
			{"name":"a","proto":"TCP","portMode":"single","port":25565},
			{"name":"bad","proto":"tcp","portMode":"single","port":0},
			{"name":"range","proto":"both","portMode":"range","portStart":30000,"portEnd":30010,"remoteStart":40000,"remoteEnd":40010}
		]
	}`)
	c, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if c.Theme != "dark" || c.Accent != "indigo" || c.Mode != "p2p" || c.P2PRole != "share" {
		t.Fatalf("normalize failed: %+v", c)
	}
	if c.SharePort != 25565 {
		t.Fatalf("share port not normalized: %d", c.SharePort)
	}
	if len(c.STUN) != 1 || c.STUN[0] != "stun.example.com:3478" {
		t.Fatalf("stun filter failed: %+v", c.STUN)
	}
	if len(c.Tunnels) != 2 {
		t.Fatalf("expected 2 valid tunnels, got %d: %+v", len(c.Tunnels), c.Tunnels)
	}
	if c.Tunnels[0].Proto != "tcp" {
		t.Fatalf("proto not normalized: %s", c.Tunnels[0].Proto)
	}
	if c.Server.ControlPort != 7000 || c.Server.PortStart != 200 || c.Server.PortEnd != 300 {
		t.Fatalf("server normalize failed: %+v", c.Server)
	}
}

func TestTunnelNormalizeRange(t *testing.T) {
	tn := Tunnel{Name: "x", Proto: "both", PortMode: "range", PortStart: 100, PortEnd: 50}
	if err := tn.Normalize(); err == nil {
		t.Fatal("expected range error")
	}
	tn = Tunnel{Name: "x", Proto: "both", PortMode: "range", PortStart: 30000, PortEnd: 30002}
	if err := tn.Normalize(); err != nil {
		t.Fatal(err)
	}
	if tn.RemoteStart != 30000 || tn.RemoteEnd != 30002 {
		t.Fatalf("remote range default failed: %+v", tn)
	}
}

func TestSaveLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	c := Default()
	if err := c.SaveFile(path); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err == nil && st.Size() == 0 {
		t.Fatal("empty config file")
	}
	got, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tunnels) != 1 || got.Tunnels[0].Name != "示例隧道" {
		t.Fatalf("unexpected loaded config: %+v", got)
	}
}

func FuzzParseConfig(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"tunnels":[{"name":"a","proto":"tcp","port":25565}]}`))
	f.Add([]byte(`null`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := Parse(data)
		if err == nil && c == nil {
			t.Fatal("nil config with nil error")
		}
	})
}
