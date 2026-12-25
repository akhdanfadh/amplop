package server

import (
	"io"
	"net"
)

// namelessListener accepts connections whose failed reads and writes do not
// name the client ([namelessConn]).
type namelessListener struct{ net.Listener }

// Accept returns the next connection as a [namelessConn]. One that is not TCP
// is returned as it is: amplop listens on TCP only.
func (l namelessListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if tcp, ok := conn.(*net.TCPConn); ok {
		return &namelessConn{tcp}, err
	}
	return conn, err
}

// namelessConn is a client's connection whose failed Read, Write, and
// ReadFrom say the cause and neither end's address. net's own text holds
// both, and reaches the log inside an unexpected error or a panic, where
// backend/README.md, "Logs and request IDs", allows no client. The errors of
// its other methods, e.g. WriteTo, Close, and SetDeadline, still hold
// addresses; no log line holds one of them.
//
// NOTE: it embeds the [*net.TCPConn], not a [net.Conn], since net/http looks
// for CloseWrite and ReadFrom on a connection, and sends a file faster with
// the second. net/http does not document this.
type namelessConn struct{ *net.TCPConn }

// Read reads as the connection does.
func (c *namelessConn) Read(b []byte) (int, error) {
	n, err := c.TCPConn.Read(b)
	return n, withoutAddresses(err)
}

// Write writes as the connection does.
func (c *namelessConn) Write(b []byte) (int, error) {
	n, err := c.TCPConn.Write(b)
	return n, withoutAddresses(err)
}

// ReadFrom sends what r holds, as the connection does.
func (c *namelessConn) ReadFrom(r io.Reader) (int64, error) {
	n, err := c.TCPConn.ReadFrom(r)
	return n, withoutAddresses(err)
}

// withoutAddresses returns err, a [net.OpError]'s addresses left out, also
// those of one inside it: a failed ReadFrom holds the failed write's. It
// keeps the type, so a timeout still counts as one.
func withoutAddresses(err error) error {
	broken, ok := err.(*net.OpError)
	if !ok {
		return err
	}
	return &net.OpError{Op: broken.Op, Net: broken.Net, Err: withoutAddresses(broken.Err)}
}
