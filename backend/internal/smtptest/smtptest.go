// Package smtptest runs mail servers on this machine for tests that send
// system email: [Server], an SMTP server on go-smtp that records the
// messages it accepts and refuses a step on request, and [Scripted], one
// that answers from a script, for replies a real server would not send.
// Each test starts its own. A server behind TLS presents
// [tlstest.Certificate], so the test program's TestMain calls
// [tlstest.TrustCA]. Only tests import it.
package smtptest

import (
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-sasl"
	gosmtp "github.com/emersion/go-smtp"
	"github.com/stretchr/testify/require"

	"amplop/internal/systememail"
	"amplop/internal/tlstest"
)

// The one account a [Server] accepts.
const (
	Username = "amplop@example.com"
	Password = "app password 7f3c"
)

// Server is an SMTP server that records the messages it accepts. Each
// field left zero behaves like a normal provider.
type Server struct {
	Security   systememail.Security
	NoSTARTTLS bool     // with [systememail.SecuritySTARTTLS], offer no STARTTLS
	Mechanisms []string // the sign-in mechanisms offered; nil offers PLAIN
	RejectMail bool     // refuse the sender with 553
	RejectRcpt bool     // refuse the recipient with 550
	RejectData bool     // refuse the message with 554

	mu       sync.Mutex
	received []Message
}

// Message is one message a [Server] accepted, with what it learned on the
// way.
type Message struct {
	Hello    string // the name the client gave in EHLO
	SignedIn string // the username it signed in with; empty without
	From, To string
	Data     []byte
}

// Start serves on a free local port until the test ends and returns the
// settings that reach it, with [Username] to sign in.
func (s *Server) Start(t testing.TB) systememail.Server {
	t.Helper()

	// go-smtp creates the session at the greeting, so the name is known.
	server := gosmtp.NewServer(gosmtp.BackendFunc(func(c *gosmtp.Conn) (gosmtp.Session, error) {
		return &session{server: s, hello: c.Hostname()}, nil
	}))
	server.Domain = "localhost"
	server.ErrorLog = log.New(io.Discard, "", 0) // refused handshakes are expected
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	switch s.Security {
	case systememail.SecurityTLS:
		listener = tls.NewListener(listener, tlsConfig(t))
	case systememail.SecuritySTARTTLS:
		if !s.NoSTARTTLS {
			server.TLSConfig = tlsConfig(t)
		}
	}
	go server.Serve(listener) //nolint:errcheck // Serve returns nil after Close; one that stops early fails the test on the greeting.
	// Close closes only the listeners Serve has taken, which it may not
	// have yet when a test ends at once, so the listener is closed too.
	t.Cleanup(func() {
		server.Close()   //nolint:errcheck // A test's server: a failed close loses nothing.
		listener.Close() //nolint:errcheck // Closed already once Serve took it.
	})

	port := listener.Addr().(*net.TCPAddr).Port
	return systememail.Server{Host: "127.0.0.1", Port: port, Security: s.Security, Username: Username}
}

// Messages returns the messages s has accepted, oldest first.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.received...)
}

// tlsConfig returns a server configuration with the program's certificate.
func tlsConfig(t testing.TB) *tls.Config {
	t.Helper()

	return &tls.Config{Certificates: []tls.Certificate{tlstest.Certificate(t)}}
}

// session is one client's conversation with a [Server].
type session struct {
	server   *Server
	hello    string
	signedIn string
	current  Message
}

func (s *session) AuthMechanisms() []string {
	if s.server.Mechanisms == nil {
		return []string{sasl.Plain}
	}
	return s.server.Mechanisms
}

func (s *session) Auth(mech string) (sasl.Server, error) {
	verify := func(username, password string) error {
		if username != Username || password != Password {
			return gosmtp.ErrAuthFailed
		}
		s.signedIn = username
		return nil
	}
	switch mech {
	case sasl.Plain:
		return sasl.NewPlainServer(func(_, username, password string) error { return verify(username, password) }), nil
	case sasl.Login:
		// go-sasl has a LOGIN client but no LOGIN server.
		return &loginServer{verify: verify}, nil
	}
	return nil, gosmtp.ErrAuthUnknownMechanism
}

func (s *session) Mail(from string, _ *gosmtp.MailOptions) error {
	if s.server.RejectMail {
		return &gosmtp.SMTPError{Code: 553, EnhancedCode: gosmtp.EnhancedCode{5, 7, 1}, Message: "Sender not allowed"}
	}
	s.current = Message{Hello: s.hello, SignedIn: s.signedIn, From: from}
	return nil
}

func (s *session) Rcpt(to string, _ *gosmtp.RcptOptions) error {
	if s.server.RejectRcpt {
		return &gosmtp.SMTPError{Code: 550, EnhancedCode: gosmtp.EnhancedCode{5, 1, 1}, Message: "No such user"}
	}
	s.current.To = to
	return nil
}

func (s *session) Data(r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if s.server.RejectData {
		return &gosmtp.SMTPError{Code: 554, EnhancedCode: gosmtp.EnhancedCode{5, 7, 1}, Message: "Email address is not verified"}
	}
	s.current.Data = data
	s.server.mu.Lock()
	s.server.received = append(s.server.received, s.current)
	s.server.mu.Unlock()
	return nil
}

func (s *session) Reset()        {}
func (s *session) Logout() error { return nil }

// loginServer is the server side of the LOGIN mechanism.
type loginServer struct {
	verify   func(username, password string) error
	username string
	step     int
}

// Next asks for the username, unless the client sent it with AUTH as go-sasl
// does, then for the password.
func (l *loginServer) Next(response []byte) ([]byte, bool, error) {
	l.step++
	switch {
	case l.step == 1 && response == nil:
		return []byte("Username:"), false, nil
	case l.username == "":
		l.username = string(response)
		return []byte("Password:"), false, nil
	}
	return nil, true, l.verify(l.username, string(response))
}

// Scripted runs script for each connection on a free local port until the
// test ends, and returns plain settings that reach it, with no username.
// A script speaks SMTP itself with [Reply] and [Expect], so it can send
// what go-smtp never would, e.g. a garbled reply.
func Scripted(t testing.TB, script func(*textproto.Conn)) systememail.Server {
	t.Helper()

	return serve(t, func(conn net.Conn) net.Conn { return conn }, script)
}

// ScriptedTLS is [Scripted] behind implicit TLS, with the program's
// certificate.
func ScriptedTLS(t testing.TB, script func(*textproto.Conn)) systememail.Server {
	t.Helper()

	config := tlsConfig(t)
	server := serve(t, func(conn net.Conn) net.Conn { return tls.Server(conn, config) }, script)
	server.Security = systememail.SecurityTLS
	return server
}

// serve runs script on each connection a local listener accepts, after
// wrap, and returns the plain server's settings.
func serve(t testing.TB, wrap func(net.Conn) net.Conn, script func(*textproto.Conn)) systememail.Server {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() }) //nolint:errcheck // A test's server: a failed close loses nothing.
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close() //nolint:errcheck // The script is done with it; a failed close loses nothing.
				script(textproto.NewConn(wrap(conn)))
			}()
		}
	}()
	return systememail.Server{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: systememail.SecurityNone}
}

// Reply writes lines to conn, each as one line of a reply, and stops at the
// first that fails.
func Reply(conn *textproto.Conn, lines ...string) {
	for _, line := range lines {
		if err := conn.PrintfLine("%s", line); err != nil {
			return
		}
	}
}

// Expect reads one command from conn and closes conn unless it starts with
// prefix, so a script stops at the first command it did not expect.
func Expect(conn *textproto.Conn, prefix string) {
	line, err := conn.ReadLine()
	if err != nil || !strings.HasPrefix(line, prefix) {
		conn.Close() //nolint:errcheck // Closing only ends the script early.
	}
}
