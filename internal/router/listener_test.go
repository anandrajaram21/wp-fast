package router

import (
	"errors"
	"net"
	"testing"
)

type fakeConn struct {
	net.Conn
	remote net.Addr
	closed bool
}

func (c *fakeConn) RemoteAddr() net.Addr { return c.remote }
func (c *fakeConn) Close() error         { c.closed = true; return nil }

type fakeListener struct {
	net.Listener
	conns []*fakeConn
}

func (l *fakeListener) Accept() (net.Conn, error) {
	if len(l.conns) == 0 {
		return nil, errors.New("closed")
	}
	c := l.conns[0]
	l.conns = l.conns[1:]
	return c, nil
}

func TestLoopbackListener(t *testing.T) {
	lan := &fakeConn{remote: &net.TCPAddr{IP: net.ParseIP("192.168.1.20"), Port: 5000}}
	v4 := &fakeConn{remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 5001}}
	v6 := &fakeConn{remote: &net.TCPAddr{IP: net.ParseIP("::1"), Port: 5002}}
	ln := loopbackListener{Listener: &fakeListener{conns: []*fakeConn{lan, v4, v6}}}

	c, err := ln.Accept()
	if err != nil || c != v4 {
		t.Fatalf("first accept = %v, %v; want loopback v4 conn", c, err)
	}
	if !lan.closed {
		t.Error("LAN connection should be closed")
	}
	if c, err = ln.Accept(); err != nil || c != v6 {
		t.Fatalf("second accept = %v, %v; want ::1 conn", c, err)
	}
	if _, err := ln.Accept(); err == nil {
		t.Fatal("expected underlying error to propagate")
	}
}

func TestIsLoopback(t *testing.T) {
	for addr, want := range map[net.Addr]bool{
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1")}:        true,
		&net.TCPAddr{IP: net.ParseIP("127.8.9.1")}:        true,
		&net.TCPAddr{IP: net.ParseIP("::ffff:127.0.0.1")}: true,
		&net.TCPAddr{IP: net.ParseIP("10.0.0.1")}:         false,
		&net.TCPAddr{IP: net.ParseIP("fe80::1")}:          false,
	} {
		if got := isLoopback(addr); got != want {
			t.Errorf("isLoopback(%v) = %v, want %v", addr, got, want)
		}
	}
}
