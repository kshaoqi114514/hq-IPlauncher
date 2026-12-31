package netx

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestIsBenignConnErr(t *testing.T) {
	benign := []error{
		nil,
		io.EOF,
		net.ErrClosed,
		context.Canceled,
		os.ErrDeadlineExceeded,
		syscall.ECONNRESET,
		syscall.EPIPE,
	}
	for _, err := range benign {
		if !IsBenignConnErr(err) {
			t.Fatalf("应判定为正常收尾：%v", err)
		}
	}
	if IsBenignConnErr(errors.New("dial tcp 127.0.0.1:1: connect: connection refused")) {
		t.Fatal("真实拨号失败不应被当作正常收尾")
	}
	if IsBenignConnErr(errors.New("protocol error")) {
		t.Fatal("协议错误不应被当作正常收尾")
	}
}

func TestVisitorTableLRUEviction(t *testing.T) {
	tb := NewVisitorTable(2)
	a := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1001}
	b := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1002}
	c := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1003}
	ida := tb.ID(a)
	time.Sleep(3 * time.Millisecond)
	idb := tb.ID(b)
	if ida == idb {
		t.Fatalf("不同来源应分配不同 ID：%d", ida)
	}
	time.Sleep(3 * time.Millisecond)
	if got := tb.ID(a); got != ida {
		t.Fatal("已有来源应复用原 ID")
	}
	time.Sleep(3 * time.Millisecond)
	idc := tb.ID(c)
	if tb.Len() != 2 {
		t.Fatalf("淘汰后条目数应为 2，实际 %d", tb.Len())
	}
	if tb.Addr(idb) != nil {
		t.Fatal("超过容量后应淘汰最久未活跃的来源")
	}
	if got := tb.Addr(ida); got == nil || got.Port != a.Port {
		t.Fatal("最近活跃来源应保留")
	}
	if got := tb.Addr(idc); got == nil || got.Port != c.Port {
		t.Fatal("新来源应可查询")
	}
}

// tcpPair 建立一对已连通的回环 TCP 连接，返回 (客户端, 服务端)。
func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := ln.Accept()
		ch <- res{c, err}
	}()
	cli, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	r := <-ch
	if r.err != nil {
		t.Fatal(r.err)
	}
	t.Cleanup(func() { _ = cli.Close(); _ = r.c.Close() })
	return cli, r.c
}

// TestPipeForwardsAndHalfCloses 验证 netx.Pipe 双向转发字节数统计与半关闭传播。
func TestPipeForwardsAndHalfCloses(t *testing.T) {
	aPeer, aConn := tcpPair(t)
	bPeer, bConn := tcpPair(t)
	_ = aPeer.SetDeadline(time.Now().Add(3 * time.Second))
	_ = bPeer.SetDeadline(time.Now().Add(3 * time.Second))

	done := make(chan struct{})
	var fromA, fromB int64
	go func() {
		fromA, fromB = Pipe(aConn, bConn, "A", "B", nil)
		close(done)
	}()

	if _, err := aPeer.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(bPeer, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("A→B 转发失败：%q err=%v", buf, err)
	}
	if _, err := bPeer.Write([]byte("world")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(aPeer, buf); err != nil || string(buf) != "world" {
		t.Fatalf("B→A 转发失败：%q err=%v", buf, err)
	}
	// B 端半关闭：Pipe 应把半关闭传播到 A 端（aPeer 读到 EOF），另一方向仍可继续。
	if cw, ok := bPeer.(*net.TCPConn); ok {
		_ = cw.CloseWrite()
	}
	_ = bPeer.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := aPeer.Read(buf); err != io.EOF {
		t.Fatalf("半关闭应传播到 A 端，实际 err=%v", err)
	}
	if _, err := aPeer.Write([]byte("tail")); err != nil {
		t.Fatalf("半关闭后另一方向仍应可写：%v", err)
	}
	tail := make([]byte, 4)
	if _, err := io.ReadFull(bPeer, tail); err != nil || string(tail) != "tail" {
		t.Fatalf("半关闭后 A→B 仍应可读：%q err=%v", tail, err)
	}
	if cw, ok := aPeer.(*net.TCPConn); ok {
		_ = cw.CloseWrite()
	}
	<-done
	if fromA != 9 || fromB != 5 {
		t.Fatalf("字节统计异常：fromA=%d fromB=%d", fromA, fromB)
	}
}
