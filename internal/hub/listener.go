package hub

import (
	"bufio"
	"crypto/tls"
	"net"
	"time"
)

// sniffListener accepts both TLS and plain HTTP connections on the same port.
// A TLS handshake starts with record type 0x16; anything else is treated as
// plain HTTP. This lets the console switch between http:// and https:// links
// without restarting the hub or binding a second port.
type sniffListener struct {
	net.Listener
	tlsConfig *tls.Config
}

func newSniffListener(ln net.Listener, tlsConfig *tls.Config) net.Listener {
	return &sniffListener{Listener: ln, tlsConfig: tlsConfig}
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (l *sniffListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		br := bufio.NewReader(c)
		first, err := br.Peek(1)
		_ = c.SetReadDeadline(time.Time{})
		if err != nil {
			_ = c.Close()
			continue
		}
		bc := &bufferedConn{Conn: c, r: br}
		if first[0] == 0x16 {
			return tls.Server(bc, l.tlsConfig), nil
		}
		return bc, nil
	}
}

// WrapListener wraps a TCP listener so the returned listener serves HTTPS and
// plain HTTP on the same address, chosen per connection by the first byte.
func (s *Server) WrapListener(ln net.Listener) net.Listener {
	return newSniffListener(ln, s.certs.TLSConfig())
}
