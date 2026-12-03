package router

import (
	"net"
)

// loopbackListener drops connections that do not originate from this machine. It lets the
// router bind the wildcard address (which macOS permits for ports <1024 without root) while
// still refusing to serve the LAN.
type loopbackListener struct {
	net.Listener
}

// Accept returns the next loopback connection, silently closing any others.
func (l loopbackListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if isLoopback(c.RemoteAddr()) {
			return c, nil
		}
		_ = c.Close()
	}
}

func isLoopback(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.IP.IsLoopback()
	case *net.UnixAddr:
		return true
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
