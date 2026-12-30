package frag

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sync"
	"testing"
	"time"
)

// memTransport 是可注入丢包/乱序的内存数据报通道，便于确定性测试。
type memTransport struct {
	mu       sync.Mutex
	q        [][]byte
	timeout  error
	sendHook func(p []byte) []byte
}

func (m *memTransport) Send(p []byte) error {
	cp := append([]byte(nil), p...)
	if m.sendHook != nil {
		cp = m.sendHook(cp)
	}
	if cp == nil {
		return nil
	}
	m.mu.Lock()
	m.q = append(m.q, cp)
	m.mu.Unlock()
	return nil
}

func (m *memTransport) Recv(timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	for {
		m.mu.Lock()
		if len(m.q) > 0 {
			p := m.q[0]
			m.q = m.q[1:]
			m.mu.Unlock()
			return p, nil
		}
		m.mu.Unlock()
		if timeout <= 0 || time.Now().After(deadline) {
			return nil, m.timeout
		}
		time.Sleep(time.Millisecond)
	}
}

var errFakeTimeout = errors.New("fake timeout")

func newPair(unit int) (*Chan, *Chan) {
	wire := &memTransport{timeout: errFakeTimeout}
	return New(wire, unit), New(wire, unit)
}

func TestWholeDatagram(t *testing.T) {
	tx, rx := newPair(1300)
	for _, n := range []int{0, 1, 100, 1299} {
		payload := bytes.Repeat([]byte{byte(n)}, n)
		if err := tx.Send(payload); err != nil {
			t.Fatalf("send %d: %v", n, err)
		}
		got, err := rx.Recv(time.Second)
		if err != nil {
			t.Fatalf("recv %d: %v", n, err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("payload %d mismatch: len=%d", n, len(got))
		}
	}
}

func TestFragmentedDatagram(t *testing.T) {
	tx, rx := newPair(1300)
	for _, n := range []int{1300, 4096, 65507, MaxPayload} {
		payload := make([]byte, n)
		for i := range payload {
			payload[i] = byte(i*31 + n)
		}
		if err := tx.Send(payload); err != nil {
			t.Fatalf("send %d: %v", n, err)
		}
		got, err := rx.Recv(2 * time.Second)
		if err != nil {
			t.Fatalf("recv %d: %v", n, err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("payload %d mismatch: len=%d", n, len(got))
		}
	}
}

func TestOutOfOrderAndDuplicateFragments(t *testing.T) {
	// 收集分片后倒序投递，并插入重复分片。
	src, _ := newPair(1300)
	var frags [][]byte
	collector := &memTransport{timeout: errFakeTimeout, sendHook: func(p []byte) []byte {
		frags = append(frags, p)
		return nil
	}}
	tx := New(collector, 1300)
	payload := bytes.Repeat([]byte("out-of-order-"), 300)
	if err := tx.Send(payload); err != nil {
		t.Fatal(err)
	}
	if len(frags) < 3 {
		t.Fatalf("期望多条分片，实际 %d", len(frags))
	}
	reorder := &memTransport{timeout: errFakeTimeout}
	for i := len(frags) - 1; i >= 0; i-- {
		reorder.q = append(reorder.q, frags[i])
	}
	reorder.q = append(reorder.q, frags[0]) // 重复分片不得破坏重组
	rx := New(reorder, 1300)
	got, err := rx.Recv(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("乱序分片重组结果不一致")
	}
	_ = src
}

func TestRejectsOversizeAndTimeout(t *testing.T) {
	tr := &memTransport{timeout: errFakeTimeout}
	c := New(tr, 1300)
	if err := c.Send(make([]byte, MaxPayload+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("超限应返回 ErrTooLarge，实际 %v", err)
	}
	if _, err := c.Recv(20 * time.Millisecond); !errors.Is(err, errFakeTimeout) {
		t.Fatalf("超时应透传底层错误，实际 %v", err)
	}
}

func TestDropsIncompleteAssemblyAfterTTL(t *testing.T) {
	tr := &memTransport{timeout: errFakeTimeout}
	rx := New(tr, 1300)
	// 正常切分，但人为丢掉第 2 个分片（idx==1），只留第 1 片在途。
	tx := New(&captureTransport{dst: tr, dropIdx: 1}, 1300)
	if err := tx.Send(make([]byte, 1300)); err != nil {
		t.Fatal(err)
	}
	// 只收到 1/2 分片：Recv 必须超时且不能返回半截数据。
	if _, err := rx.Recv(30 * time.Millisecond); !errors.Is(err, errFakeTimeout) {
		t.Fatalf("不完整分片不应返回数据：%v", err)
	}
}

// captureTransport 把分片原样转发到 dst，并丢弃指定序号的分片。
type captureTransport struct {
	dst     *memTransport
	dropIdx uint16
}

func (c *captureTransport) Send(p []byte) error {
	if len(p) > fragmentHeaderLen && p[0] == typeFragment && binary.BigEndian.Uint16(p[5:7]) == c.dropIdx {
		return nil
	}
	return c.dst.Send(p)
}

func (c *captureTransport) Recv(timeout time.Duration) ([]byte, error) {
	return c.dst.Recv(timeout)
}
