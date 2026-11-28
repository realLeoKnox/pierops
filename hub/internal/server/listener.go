package server

import (
	"net"
	"os"
	"strconv"
	"sync"
)

// Includes idle/header-reading connections and hijacked WebSockets, not just
// handlers which have already passed request decoding or authentication.
type boundedListener struct {
	net.Listener
	slots chan struct{}
	done  chan struct{}
	once  sync.Once
}
type boundedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func connectionLimit() (int, error) {
	raw := os.Getenv("PIEROPS_MAX_CONNECTIONS")
	if raw == "" {
		return 512, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 16 || n > 65536 {
		return 0, &net.AddrError{Err: "PIEROPS_MAX_CONNECTIONS must be between 16 and 65536", Addr: "configuration"}
	}
	return n, nil
}
func boundListener(listener net.Listener, limit int) *boundedListener {
	return &boundedListener{Listener: listener, slots: make(chan struct{}, limit), done: make(chan struct{})}
}
func (l *boundedListener) Accept() (net.Conn, error) {
	select {
	case l.slots <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	conn, err := l.Listener.Accept()
	if err != nil {
		<-l.slots
		return nil, err
	}
	return &boundedConn{Conn: conn, release: func() { <-l.slots }}, nil
}
func (l *boundedListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}
func (c *boundedConn) Close() error { err := c.Conn.Close(); c.once.Do(c.release); return err }
