package server

import (
	"net"
	"testing"
	"time"
)

func TestConnectionLimitIncludesIdleAndHijackedConnections(t *testing.T) {
	base, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := boundListener(base, 1)
	defer listener.Close()
	first, err := net.Dial("tcp", base.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	second, err := net.Dial("tcp", base.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	next := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			next <- conn
		}
	}()
	select {
	case conn := <-next:
		conn.Close()
		t.Fatal("idle connection bypassed capacity")
	case <-time.After(30 * time.Millisecond):
	}
	accepted.Close()
	accepted.Close()
	select {
	case conn := <-next:
		conn.Close()
	case <-time.After(time.Second):
		t.Fatal("slot not released by connection close")
	}
	listener.Close()
	if _, err := listener.Accept(); err == nil {
		t.Fatal("closed listener accepted a connection")
	}
}
