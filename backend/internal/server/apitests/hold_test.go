package apitests

import (
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/provider/google/googleemulator"
)

// A hold that no request matched fails the test when it ends.
func TestHoldUnmatched(t *testing.T) {
	t.Parallel()
	gmail := googleemulator.Start(t, googleemulator.Seed{Clients: []googleemulator.Client{{ID: "client", Secret: "secret"}}})
	var check *failureRecorder

	t.Run("hold", func(t *testing.T) {
		check = &failureRecorder{TB: t}
		gmail.Hold(check, http.MethodPost, "/gmail/v1/users/me/messages/send")
	})

	assert.True(t, check.Failed(), "a hold no request matched passed")
	assert.Contains(t, check.Messages(), "no POST /gmail/v1/users/me/messages/send request reached the Google emulator")
}

// A hold whose request matched but got no reply to hold, e.g. because the
// client's body broke off, fails the test when it ends.
func TestHoldNoReply(t *testing.T) {
	t.Parallel()
	gmail := googleemulator.Start(t, googleemulator.Seed{Clients: []googleemulator.Client{{ID: "client", Secret: "secret"}}})
	var check *failureRecorder

	t.Run("hold", func(t *testing.T) {
		check = &failureRecorder{TB: t}
		// The emulator answers a token request only once it has read the
		// whole body. A Gmail call without a token it refuses from its
		// headers alone, and that refusal, if it comes before the body
		// breaks off, is a reply the hold holds.
		gmail.Hold(check, http.MethodPost, "/oauth2/token")

		// A request whose body ends before its stated length: the proxy
		// cannot pass it on, and answers once it gave up.
		conn, err := net.Dial("tcp", gmail.BaseURL.Host)
		require.NoError(t, err)
		defer conn.Close()
		_, err = io.WriteString(conn, "POST /oauth2/token HTTP/1.1\r\nHost: "+gmail.BaseURL.Host+"\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 100\r\n\r\ngrant_type=")
		require.NoError(t, err)
		require.NoError(t, conn.(*net.TCPConn).CloseWrite())
		_, err = io.ReadAll(conn)
		require.NoError(t, err)
	})

	assert.True(t, check.Failed(), "a hold whose request got no reply passed")
	assert.Contains(t, check.Messages(), "got no reply to hold")
}
