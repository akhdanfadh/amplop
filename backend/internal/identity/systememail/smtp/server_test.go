package smtp

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/util/sensitive"
)

const (
	testUsername = smtptest.Username
	testPassword = smtptest.Password
	testTimeout  = 2 * time.Second
	testHello    = "mail.example.com"
)

func testMessage() systememail.Message {
	return systememail.Message{
		FromAddress: "amplop@example.com",
		FromName:    "amplop",
		To:          "admin@example.org",
		Subject:     "Test message from amplop",
		Body:        sensitive.NewText("This is a test message from amplop.\nIt needs no reply.\n"),
	}
}

// plainDial opens a connection with no check: these tests hold the exchange,
// not the guard.
func plainDial(ctx context.Context, network, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

// failure returns the reason a send failed and requires that it is a
// [*systememail.SendError].
func failure(t *testing.T, err error) systememail.Reason {
	t.Helper()

	var failed *systememail.SendError
	require.ErrorAs(t, err, &failed)
	return failed.Reason
}

// closedPort returns a local port with nothing listening.
func closedPort(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	return port
}

// silentServer accepts connections and never writes to them.
func silentServer(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			conn.Close()
		}
	})
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	number, err := strconv.Atoi(port)
	require.NoError(t, err)
	return number
}
