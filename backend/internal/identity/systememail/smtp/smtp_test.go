package smtp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/textproto"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-sasl"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/outbound"
	"amplop/internal/testkit/tlstest"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

func TestSendAccepted(t *testing.T) {
	for _, c := range []struct {
		security   systememail.Security
		mechanisms []string
		signIn     bool
	}{
		{systememail.SecurityTLS, nil, true},
		{systememail.SecuritySTARTTLS, nil, true},
		{systememail.SecuritySTARTTLS, []string{sasl.Login}, true},
		{systememail.SecuritySTARTTLS, []string{sasl.Login, sasl.Plain}, true},
		{systememail.SecurityNone, nil, false},
	} {
		t.Run(string(c.security)+" "+strings.Join(c.mechanisms, ""), func(t *testing.T) {
			fake := &smtptest.Server{Security: c.security, Mechanisms: c.mechanisms}
			server := fake.Start(t)
			if !c.signIn {
				server.Username = ""
			}
			sender := &Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}

			err := sender.Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())
			require.NoError(t, err)

			got := fake.Messages()
			require.Len(t, got, 1)
			assert.Equal(t, testHello, got[0].Hello)
			assert.Equal(t, server.Username, got[0].SignedIn)
			assert.Equal(t, "amplop@example.com", got[0].From)
			assert.Equal(t, "admin@example.org", got[0].To)
		})
	}
}

// The greeting names amplop's public host; an IP address becomes an address
// literal (RFC 5321 section 4.1.3).
func TestNewSenderHello(t *testing.T) {
	for _, c := range []struct {
		host string
		want string
	}{
		{"mail.example.com", "mail.example.com"},
		{"localhost", "localhost"},
		{"127.0.0.1", "[127.0.0.1]"},
		{"::1", "[IPv6:::1]"},
		{"2001:db8::1", "[IPv6:2001:db8::1]"},
	} {
		t.Run(c.host, func(t *testing.T) {
			fake := &smtptest.Server{Security: systememail.SecurityNone}
			server := fake.Start(t)
			server.Username = ""
			sender := NewSender(c.host, plainDial, microtime.Now)

			err := sender.Send(t.Context(), server, sensitive.Text{}, testMessage())
			require.NoError(t, err)

			got := fake.Messages()
			require.Len(t, got, 1)
			assert.Equal(t, c.want, got[0].Hello)
		})
	}
}

// A sender built as amplop start builds it, trusting the system's
// certificates, reaches a server behind TLS: TestMain makes the test
// authority that signs the server's certificate the system's only one.
func TestNewSenderSystemCertificates(t *testing.T) {
	for _, security := range []systememail.Security{systememail.SecurityTLS, systememail.SecuritySTARTTLS} {
		t.Run(string(security), func(t *testing.T) {
			fake := &smtptest.Server{Security: security}
			server := fake.Start(t)

			err := NewSender("amplop.example.com", plainDial, microtime.Now).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())
			require.NoError(t, err)

			assert.Len(t, fake.Messages(), 1)
		})
	}
}

func TestSendMessage(t *testing.T) {
	fake := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
	server := fake.Start(t)
	message := testMessage()
	message.FromName = "amplop, Mail Ünit"

	err := (&Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), message)
	require.NoError(t, err)

	got := fake.Messages()
	require.Len(t, got, 1)
	reader, err := mail.CreateReader(bytes.NewReader(got[0].Data))
	require.NoError(t, err)
	from, err := reader.Header.AddressList("From")
	require.NoError(t, err)
	assert.Equal(t, []*mail.Address{{Name: "amplop, Mail Ünit", Address: "amplop@example.com"}}, from)
	to, err := reader.Header.AddressList("To")
	require.NoError(t, err)
	assert.Equal(t, []*mail.Address{{Address: "admin@example.org"}}, to)
	subject, err := reader.Header.Subject()
	require.NoError(t, err)
	assert.Equal(t, "Test message from amplop", subject)
	date, err := reader.Header.Date()
	require.NoError(t, err)
	assert.WithinDuration(t, microtime.Now(), date, time.Minute)
	id, err := reader.Header.MessageID()
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(id, "@example.com"), id)
	contentType, params, err := reader.Header.ContentType()
	require.NoError(t, err)
	assert.Equal(t, "text/plain", contentType)
	assert.Equal(t, "utf-8", params["charset"])
	part, err := reader.NextPart()
	require.NoError(t, err)
	body, err := io.ReadAll(part.Body)
	require.NoError(t, err)
	assert.Equal(t, "This is a test message from amplop.\r\nIt needs no reply.\r\n", string(body))
}

func TestSendFailure(t *testing.T) {
	for _, c := range []struct {
		name   string
		fake   *smtptest.Server
		change func(*systememail.Server, *Sender)
		want   systememail.Reason
	}{
		{"nothing listening", &smtptest.Server{Security: systememail.SecurityNone}, func(server *systememail.Server, _ *Sender) {
			server.Port = closedPort(t)
		}, systememail.ReasonConnect},
		{"TLS certificate not trusted", &smtptest.Server{Security: systememail.SecurityTLS}, func(_ *systememail.Server, sender *Sender) {
			sender.roots = x509.NewCertPool()
		}, systememail.ReasonTLS},
		{"STARTTLS certificate not trusted", &smtptest.Server{Security: systememail.SecuritySTARTTLS}, func(_ *systememail.Server, sender *Sender) {
			sender.roots = x509.NewCertPool()
		}, systememail.ReasonTLS},
		{"TLS to a plain server", &smtptest.Server{Security: systememail.SecurityNone}, func(server *systememail.Server, _ *Sender) {
			server.Security = systememail.SecurityTLS
		}, systememail.ReasonTLS},
		{"no supported sign-in", &smtptest.Server{Security: systememail.SecurityTLS, Mechanisms: []string{"XOAUTH2"}}, nil, systememail.ReasonAuth},
		{"no sign-in offered", &smtptest.Server{Security: systememail.SecurityTLS, Mechanisms: []string{}}, nil, systememail.ReasonAuth},
		{"sender refused", &smtptest.Server{Security: systememail.SecurityTLS, RejectMail: true}, nil, systememail.ReasonSender},
		{"recipient refused", &smtptest.Server{Security: systememail.SecurityTLS, RejectRcpt: true}, nil, systememail.ReasonRecipient},
		{"message refused", &smtptest.Server{Security: systememail.SecurityTLS, RejectData: true}, nil, systememail.ReasonSender},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := c.fake.Start(t)
			sender := &Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}
			if c.change != nil {
				c.change(&server, sender)
			}

			err := sender.Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

			assert.Equal(t, c.want, failure(t, err))
			assert.NotContains(t, err.Error(), testPassword)
			assert.Empty(t, c.fake.Messages())
		})
	}
}

// A sender with the guard's dial function, as amplop start builds it, does
// not connect to a cloud platform's own service, e.g. its metadata service:
// the send fails at connect.
func TestSendAddressRefused(t *testing.T) {
	for _, host := range []string{"169.254.169.254", "fd00:ec2::254", "168.63.129.16"} {
		t.Run(host, func(t *testing.T) {
			// Given a sender under the guard's floor rule. Without the check,
			// it waits for an answer nobody may give.
			sender := NewSender(testHello, outbound.NewFloorDial(slog.New(slog.DiscardHandler)), microtime.Now)
			ctx, cancel := context.WithTimeout(t.Context(), callerMargin+testTimeout)
			defer cancel()

			// When it sends to a server at host.
			err := sender.Send(ctx, systememail.Server{Host: host, Port: 25, Security: systememail.SecurityNone}, sensitive.Text{}, testMessage())

			// Then the guard refused the address.
			assert.Equal(t, systememail.ReasonConnect, failure(t, err))
			assert.ErrorIs(t, err, outbound.ErrRefused)
		})
	}
}

// A server that does not offer STARTTLS is a tls failure. [Sender.Send] detects
// it by go-smtp's error text, so this fails if an upgrade changes that text.
func TestSendSTARTTLSMissing(t *testing.T) {
	fake := &smtptest.Server{Security: systememail.SecuritySTARTTLS, NoSTARTTLS: true}
	server := fake.Start(t)

	err := (&Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

	assert.Equal(t, systememail.ReasonTLS, failure(t, err), "STARTTLS is required, never skipped")
	assert.Empty(t, fake.Messages())
}

// A server that accepts the connection but never answers is a timeout,
// reported before the caller's own deadline.
func TestSendTimeout(t *testing.T) {
	for _, security := range []systememail.Security{systememail.SecurityTLS, systememail.SecuritySTARTTLS, systememail.SecurityNone} {
		t.Run(string(security), func(t *testing.T) {
			port := silentServer(t)
			sender := &Sender{timeout: 200 * time.Millisecond, hello: testHello, now: microtime.Now, dial: plainDial}
			server := systememail.Server{Host: "127.0.0.1", Port: port, Security: security}
			start := microtime.Now()

			err := sender.Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

			assert.Equal(t, systememail.ReasonTimeout, failure(t, err))
			assert.Less(t, time.Since(start), testTimeout)
		})
	}
}

// When the caller gives up, the server is not to blame.
func TestSendCanceled(t *testing.T) {
	port := silentServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	server := systememail.Server{Host: "127.0.0.1", Port: port, Security: systememail.SecurityNone}

	err := (&Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}).Send(ctx, server, sensitive.NewText(testPassword), testMessage())

	require.ErrorIs(t, err, context.Canceled)
	var failed *systememail.SendError
	assert.NotErrorAs(t, err, &failed)
}

// Replies a go-smtp server would not send, from a scripted conversation.
func TestSendScripted(t *testing.T) {
	for _, c := range []struct {
		name     string
		security systememail.Security
		script   func(*textproto.Conn)
		want     systememail.Reason
	}{
		{"greeting refused", systememail.SecurityNone, func(conn *textproto.Conn) {
			smtptest.Reply(conn, "554 No SMTP service here")
		}, systememail.ReasonConnect},
		{"STARTTLS refused", systememail.SecuritySTARTTLS, func(conn *textproto.Conn) {
			smtptest.Reply(conn, "220 localhost")
			smtptest.Expect(conn, "EHLO")
			smtptest.Reply(conn, "250-localhost", "250 STARTTLS")
			smtptest.Expect(conn, "STARTTLS")
			smtptest.Reply(conn, "454 TLS not available")
		}, systememail.ReasonTLS},
		{"closed during the message", systememail.SecurityNone, func(conn *textproto.Conn) {
			smtptest.Reply(conn, "220 localhost")
			smtptest.Expect(conn, "EHLO")
			smtptest.Reply(conn, "250 localhost")
			smtptest.Expect(conn, "MAIL")
			smtptest.Reply(conn, "250 OK")
			smtptest.Expect(conn, "RCPT")
			smtptest.Reply(conn, "250 OK")
			smtptest.Expect(conn, "DATA")
			smtptest.Reply(conn, "354 Go ahead")
			smtptest.Expect(conn, "")
		}, systememail.ReasonConnect},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := smtptest.Scripted(t, c.script)
			server.Security = c.security

			err := (&Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

			assert.Equal(t, c.want, failure(t, err))
		})
	}
}

// A send is unconfirmed only when the server got the whole message and no
// readable answer came back, so the message may have been accepted. A 4xx
// or 5xx refusal, and any failure before the message ends, is not.
func TestSendUnconfirmed(t *testing.T) {
	// upToMessage answers everything up to and including the message, then
	// runs after.
	upToMessage := func(after func(*textproto.Conn)) func(*textproto.Conn) {
		return func(conn *textproto.Conn) {
			smtptest.Reply(conn, "220 localhost")
			smtptest.Expect(conn, "EHLO")
			smtptest.Reply(conn, "250 localhost")
			smtptest.Expect(conn, "MAIL")
			smtptest.Reply(conn, "250 OK")
			smtptest.Expect(conn, "RCPT")
			smtptest.Reply(conn, "250 OK")
			smtptest.Expect(conn, "DATA")
			smtptest.Reply(conn, "354 Go ahead")
			if _, err := conn.ReadDotBytes(); err != nil {
				return
			}
			after(conn)
		}
	}
	for _, c := range []struct {
		name        string
		script      func(*textproto.Conn)
		reason      systememail.Reason
		unconfirmed bool
	}{
		{"closed after the message", upToMessage(func(*textproto.Conn) {}), systememail.ReasonConnect, true},
		{"silent after the message", upToMessage(func(*textproto.Conn) { <-t.Context().Done() }), systememail.ReasonTimeout, true},
		{"refused the message", upToMessage(func(conn *textproto.Conn) { smtptest.Reply(conn, "554 Rejected") }), systememail.ReasonSender, false},
		{"garbled answer", upToMessage(func(conn *textproto.Conn) { smtptest.Reply(conn, "queued, thanks") }), systememail.ReasonSender, true},
		{"unexpected success code", upToMessage(func(conn *textproto.Conn) { smtptest.Reply(conn, "354 Go ahead") }), systememail.ReasonSender, true},
		{"overlong answer", upToMessage(func(conn *textproto.Conn) { smtptest.Reply(conn, "250 "+strings.Repeat("x", 3000)) }), systememail.ReasonSender, true},
		{"refused the recipient", func(conn *textproto.Conn) {
			smtptest.Reply(conn, "220 localhost")
			smtptest.Expect(conn, "EHLO")
			smtptest.Reply(conn, "250 localhost")
			smtptest.Expect(conn, "MAIL")
			smtptest.Reply(conn, "250 OK")
			smtptest.Expect(conn, "RCPT")
			smtptest.Reply(conn, "550 No such user")
		}, systememail.ReasonRecipient, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := smtptest.Scripted(t, c.script)

			err := (&Sender{timeout: 500 * time.Millisecond, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

			var failed *systememail.SendError
			require.ErrorAs(t, err, &failed)
			assert.Equal(t, c.reason, failed.Reason)
			assert.Equal(t, c.unconfirmed, failed.Unconfirmed)
		})
	}
}

// A 5xx refusal is permanent, whatever the step; a 4xx refusal or a dropped
// connection is not. A refusal's numbers are its code, and a dropped
// connection has none. None of them is unconfirmed.
func TestSendPermanent(t *testing.T) {
	// upTo answers everything before command, then answers it with answer.
	upTo := func(command string, answer func(*textproto.Conn)) func(*textproto.Conn) {
		return func(conn *textproto.Conn) {
			smtptest.Reply(conn, "220 localhost")
			smtptest.Expect(conn, "EHLO")
			smtptest.Reply(conn, "250 localhost")
			for _, next := range []string{"MAIL", "RCPT", "DATA"} {
				smtptest.Expect(conn, next)
				if next == command {
					answer(conn)
					return
				}
				smtptest.Reply(conn, "250 OK")
			}
		}
	}
	refuse := func(line string) func(*textproto.Conn) {
		return func(conn *textproto.Conn) { smtptest.Reply(conn, line) }
	}
	for _, c := range []struct {
		name      string
		security  systememail.Security
		script    func(*textproto.Conn)
		reason    systememail.Reason
		code      string
		permanent bool
	}{
		{"greeting refused", systememail.SecurityNone, refuse("554 No SMTP service here"), systememail.ReasonConnect, "554", true},
		{"STARTTLS refused", systememail.SecuritySTARTTLS, func(conn *textproto.Conn) {
			smtptest.Reply(conn, "220 localhost")
			smtptest.Expect(conn, "EHLO")
			smtptest.Reply(conn, "250-localhost", "250 STARTTLS")
			smtptest.Expect(conn, "STARTTLS")
			smtptest.Reply(conn, "554 TLS not available")
		}, systememail.ReasonTLS, "554", true},
		{"sender refused", systememail.SecurityNone, upTo("MAIL", refuse("553 Sender not allowed")), systememail.ReasonSender, "553", true},
		{"recipient refused", systememail.SecurityNone, upTo("RCPT", refuse("550 No such user")), systememail.ReasonRecipient, "550", true},
		{"recipient refused with an enhanced code", systememail.SecurityNone, upTo("RCPT", refuse("550 5.1.1 No such user")), systememail.ReasonRecipient, "550 5.1.1", true},
		{"recipient refused for now", systememail.SecurityNone, upTo("RCPT", refuse("450 Greylisted, try again later")), systememail.ReasonRecipient, "450", false},
		{"closed at the recipient", systememail.SecurityNone, upTo("RCPT", func(*textproto.Conn) {}), systememail.ReasonConnect, "", false},
		{"message refused", systememail.SecurityNone, upTo("DATA", func(conn *textproto.Conn) {
			smtptest.Reply(conn, "354 Go ahead")
			if _, err := conn.ReadDotBytes(); err != nil {
				return
			}
			smtptest.Reply(conn, "554 Rejected")
		}), systememail.ReasonSender, "554", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := smtptest.Scripted(t, c.script)
			server.Security = c.security

			err := (&Sender{timeout: 500 * time.Millisecond, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

			var failed *systememail.SendError
			require.ErrorAs(t, err, &failed)
			assert.Equal(t, c.reason, failed.Reason)
			assert.Equal(t, c.code, failed.Code)
			assert.Equal(t, c.permanent, failed.Permanent)
			assert.False(t, failed.Unconfirmed)
		})
	}
}

// A connection the server drops at a step reads as connect, not as a refusal
// of the step: it is not permanent and has no code. "closed at the
// recipient" in TestSendPermanent is the third way to drop one.
func TestSendDropped(t *testing.T) {
	certificate, err := tlstest.ServerCertificate()
	require.NoError(t, err)
	plain := func(conn net.Conn) net.Conn { return conn }
	overTLS := func(conn net.Conn) net.Conn {
		return tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}})
	}
	for _, c := range []struct {
		name     string
		security systememail.Security
		wrap     func(net.Conn) net.Conn
		drop     func(*net.TCPConn) error // what the server does before it closes
		cause    error
	}{
		{"a reset connection reads as connect", systememail.SecurityNone, plain, func(conn *net.TCPConn) error {
			return conn.SetLinger(0) // closing then sends a reset
		}, syscall.ECONNRESET},
		{"a connection closed inside a TLS record reads as connect", systememail.SecurityTLS, overTLS, func(conn *net.TCPConn) error {
			// The header of a 32-byte record (RFC 8446, section 5.1) and one
			// byte of it.
			_, err := conn.Write([]byte{23, 3, 3, 0, 32, 0})
			return err
		}, io.ErrUnexpectedEOF},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a server that drops the connection at the recipient.
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			go func() {
				raw, err := listener.Accept()
				if err != nil {
					return
				}
				defer raw.Close()
				conn := textproto.NewConn(c.wrap(raw))
				smtptest.Reply(conn, "220 localhost")
				smtptest.Expect(conn, "EHLO")
				smtptest.Reply(conn, "250 localhost")
				smtptest.Expect(conn, "MAIL")
				smtptest.Reply(conn, "250 OK")
				smtptest.Expect(conn, "RCPT")
				assert.NoError(t, c.drop(raw.(*net.TCPConn)))
			}()
			server := systememail.Server{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Security: c.security}

			// When a message is sent to it.
			err = (&Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

			// Then the failure is the connection's.
			var failed *systememail.SendError
			require.ErrorAs(t, err, &failed)
			require.ErrorIs(t, failed.Err, c.cause)
			assert.Equal(t, systememail.ReasonConnect, failed.Reason)
			assert.Empty(t, failed.Code)
			assert.False(t, failed.Permanent)
			assert.False(t, failed.Unconfirmed)
		})
	}
}

// A 5xx refusal stays permanent when time runs out afterwards: go-smtp
// answers a refused sign-in with "*" and waits, and a server that stays
// silent turns the send into a timeout.
func TestSendPermanentTimeout(t *testing.T) {
	server := smtptest.ScriptedTLS(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		smtptest.Expect(conn, "EHLO")
		smtptest.Reply(conn, "250-localhost", "250 AUTH PLAIN")
		smtptest.Expect(conn, "AUTH")
		smtptest.Reply(conn, "535 Authentication failed")
		smtptest.Expect(conn, "*")
		<-t.Context().Done()
	})
	server.Username = testUsername

	err := (&Sender{timeout: 500 * time.Millisecond, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

	var failed *systememail.SendError
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, systememail.ReasonTimeout, failed.Reason)
	assert.True(t, failed.Permanent)
}

// failingWrites wraps a connection so writes fail once the message's final
// dot is among them, as when the connection breaks while amplop flushes the
// message's end.
type failingWrites struct {
	net.Conn
}

func (c failingWrites) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("\r\n.\r\n")) {
		return 0, net.ErrClosed
	}
	return c.Conn.Write(b)
}

// A failure while flushing the message's end means the final dot never left
// amplop, so the server cannot have accepted the message: not unconfirmed.
func TestSendFinalWriteFailed(t *testing.T) {
	server := smtptest.Scripted(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		smtptest.Expect(conn, "EHLO")
		smtptest.Reply(conn, "250 localhost")
		smtptest.Expect(conn, "MAIL")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "RCPT")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "DATA")
		smtptest.Reply(conn, "354 Go ahead")
		<-t.Context().Done()
	})
	sender := &Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		return failingWrites{conn}, err
	}}

	err := sender.Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())

	var failed *systememail.SendError
	require.ErrorAs(t, err, &failed)
	assert.False(t, failed.Unconfirmed)
}

// A caller giving up while amplop waits for the answer to a complete message
// still learns the send is unconfirmed; one giving up earlier does not.
func TestSendCanceledUnconfirmed(t *testing.T) {
	// Given a server that has the whole message and never answers, and a
	// caller that gives up as soon as it does.
	ctx, cancel := context.WithCancel(t.Context())
	server := smtptest.Scripted(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		smtptest.Expect(conn, "EHLO")
		smtptest.Reply(conn, "250 localhost")
		smtptest.Expect(conn, "MAIL")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "RCPT")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "DATA")
		smtptest.Reply(conn, "354 Go ahead")
		if _, err := conn.ReadDotBytes(); err != nil {
			return
		}
		cancel()
		<-t.Context().Done()
	})

	// When it sends.
	err := (&Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}).Send(ctx, server, sensitive.NewText(testPassword), testMessage())

	// Then the error is still the cancellation, unconfirmed, at the step
	// that was waiting.
	require.ErrorIs(t, err, context.Canceled)
	var failed *systememail.SendError
	require.ErrorAs(t, err, &failed)
	assert.True(t, failed.Unconfirmed)
	assert.Equal(t, systememail.ReasonSender, failed.Reason)
}

// A server that never stops replying is cut off at the size limit, and the
// failure reads as connect, not as the step it cut off.
func TestSendReplyLimit(t *testing.T) {
	// 4096 lines a write: written one at a time, the 95,000 lines to the
	// size limit took over testTimeout under the race detector on GitHub's
	// runner.
	lines := bytes.Repeat([]byte("250-hello\r\n"), 4096)
	server := smtptest.Scripted(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		smtptest.Expect(conn, "EHLO")
		smtptest.Reply(conn, "250 localhost")
		// The flood answers MAIL, whose own reason is sender, so a lost
		// mapping of the size limit to connect would show.
		smtptest.Expect(conn, "MAIL")
		for {
			if _, err := conn.W.Write(lines); err != nil {
				return
			}
			if err := conn.W.Flush(); err != nil {
				return
			}
		}
	})

	// A request's time: longer than testTimeout, for the reason above, and
	// short enough that a lost size limit fails before it fills the memory.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := NewSender(testHello, plainDial, microtime.Now).Send(ctx, server, sensitive.NewText(testPassword), testMessage())

	assert.Equal(t, systememail.ReasonConnect, failure(t, err))
	require.ErrorIs(t, err, errTooLong)
}

// A server that accepts the message but never answers QUIT does not hold the send.
func TestSendQuitUnanswered(t *testing.T) {
	server := smtptest.Scripted(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		for {
			line, err := conn.ReadLine()
			if err != nil || line == "QUIT" {
				<-t.Context().Done()
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				smtptest.Reply(conn, "250 localhost")
			case line == "DATA":
				smtptest.Reply(conn, "354 Go ahead")
				if _, err := conn.ReadDotBytes(); err != nil {
					return
				}
				smtptest.Reply(conn, "250 Queued")
			default:
				smtptest.Reply(conn, "250 OK")
			}
		}
	})
	start := microtime.Now()

	err := (&Sender{timeout: 5 * time.Second, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, sensitive.NewText(testPassword), testMessage())
	require.NoError(t, err)

	assert.Less(t, time.Since(start), 3*time.Second)
}

// A send ends sendTimeout after it starts, as from a job, and before the
// deadline of a caller that has one, as in a request, which then still has
// time to record the result.
func TestSendTimeLimit(t *testing.T) {
	for _, c := range []struct {
		name     string
		deadline time.Duration // zero: the caller set none
		want     time.Duration
	}{
		// sendTimeout says why so long.
		{"a caller without a deadline, as a job, gets 5 minutes", 0, 5 * time.Minute},
		{"a caller with an hour gets 5 minutes", time.Hour, 5 * time.Minute},
		// callerMargin says why 2 seconds less.
		{"a caller with 10 seconds, as a request, gets 8", 10 * time.Second, 8 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The clock of a synctest bubble is fake, so nothing waits.
			synctest.Test(t, func(t *testing.T) {
				// Given a mail server that never answers.
				sender := NewSender(testHello, func(ctx context.Context, _, _ string) (net.Conn, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				}, microtime.Now)
				ctx := t.Context()
				if c.deadline != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, c.deadline)
					defer cancel()
				}
				start := microtime.Now()

				// When a message is sent to it.
				err := sender.Send(ctx, systememail.Server{Host: "127.0.0.1", Port: 25, Security: systememail.SecurityNone}, sensitive.NewText(testPassword), testMessage())

				// Then the send ends as a timeout, with the caller's time left.
				assert.Equal(t, systememail.ReasonTimeout, failure(t, err))
				assert.Equal(t, c.want, time.Since(start))
				assert.NoError(t, ctx.Err())
			})
		})
	}
}

// pipeConn is an end of a [net.Pipe] that reports its own close as
// [net.ErrClosed], which the net package documents for a network connection.
// TestSendCanceledUnconfirmed closes a real one.
type pipeConn struct{ net.Conn }

func (c pipeConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	return n, networkClose("read", err)
}

func (c pipeConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	return n, networkClose("write", err)
}

// networkClose returns err, a closed pipe's as a network connection's op
// would return it.
func networkClose(op string, err error) error {
	if errors.Is(err, io.ErrClosedPipe) {
		return &net.OpError{Op: op, Net: "tcp", Err: net.ErrClosed}
	}
	return err
}

// A timeout's error names the step that was waiting, without nesting its
// SendError.
func TestSendTimeoutCause(t *testing.T) {
	for _, c := range []struct {
		name    string
		answers []string // what the server says, one line per command after the first
		step    string
	}{
		{"a server that never greets waits at connect", nil, "connect"},
		{"a server silent after MAIL waits at sender", []string{"220 localhost", "250 localhost"}, "sender"},
		{"a server silent after RCPT waits at recipient", []string{"220 localhost", "250 localhost", "250 OK"}, "recipient"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Given a server that goes silent, and a caller with a
				// request's time.
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				client, server := net.Pipe()
				go func() {
					conn := textproto.NewConn(server)
					defer conn.Close()
					for i, answer := range c.answers {
						if i > 0 {
							if _, err := conn.ReadLine(); err != nil {
								return
							}
						}
						smtptest.Reply(conn, answer)
					}
					_, _ = io.Copy(io.Discard, server)
				}()
				sender := &Sender{
					timeout: time.Hour, hello: testHello, now: microtime.Now,
					dial: func(context.Context, string, string) (net.Conn, error) { return pipeConn{client}, nil },
				}

				// When it sends.
				err := sender.Send(ctx, systememail.Server{Host: "mail.example.com", Port: 25, Security: systememail.SecurityNone}, sensitive.NewText(testPassword), testMessage())

				// Then the timeout names the step.
				var failed *systememail.SendError
				require.ErrorAs(t, err, &failed)
				assert.Equal(t, systememail.ReasonTimeout, failed.Reason)
				assert.NotErrorAs(t, failed.Err, new(*systememail.SendError))
				assert.Contains(t, failed.Err.Error(), "waiting at "+c.step+": ")
			})
		})
	}
}
