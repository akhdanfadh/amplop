package mailapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/sensitive"
)

// The outcomes the Google emulator cannot play, as its consent page grants
// every permission and every account has Gmail. The server tests hold the
// others.
func TestCallbackOutcome(t *testing.T) {
	cases := []struct {
		err  error
		want connectOutcome
	}{
		{connectedaccount.ErrGmailNotGranted, outcomeGmailNotGranted},
		{connectedaccount.ErrNoGmail, outcomeNoGmail},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, callbackOutcome(tc.err), tc.err.Error())
	}
}

// The contract lists every outcome the landing route reads.
func TestConnectOutcomeSchema(t *testing.T) {
	api := httpapi.New(discard, nil, httpapi.Options{})
	Register(api, nil, nil, nil, nil, nil, nil, nil, discard)
	doc, err := api.OpenAPI()
	require.NoError(t, err)

	assert.Contains(t, string(doc), `"ConnectOutcome"`)
	for _, outcome := range connectOutcomes {
		assert.Contains(t, string(doc), `"`+string(outcome)+`"`)
	}
}

// A failure that ended a connection has the level it has in any other
// request. A client that left hides neither Google's failure nor an account
// that went; what is on amplop's side is then the kit's to log.
func TestConnectFailureLevel(t *testing.T) {
	// Given
	late, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	left, leave := context.WithCancel(t.Context())
	leave()
	for name, c := range map[string]struct {
		ctx    context.Context
		err    error
		want   slog.Level
		logged bool
	}{
		"out of time":                         {late, context.DeadlineExceeded, slog.LevelWarn, true},
		"a bug, out of time":                  {late, errors.New("bug"), slog.LevelError, true},
		"a step out of time, not the request": {t.Context(), context.DeadlineExceeded, slog.LevelError, true},
		"a call cancelled, not the client":    {t.Context(), context.Canceled, slog.LevelError, true},
		"account disconnected":                {t.Context(), connectedaccount.ErrNotFound, slog.LevelInfo, true},
		"account disconnected, left":          {left, connectedaccount.ErrNotFound, slog.LevelInfo, true},
		"google failed, left":                 {left, fmt.Errorf("%w: invalid_client", connectedaccount.ErrGrantFailed), slog.LevelWarn, true},
		"database down, left":                 {left, errors.New("database down"), slog.LevelError, false},
	} {
		t.Run(name, func(t *testing.T) {
			// When
			level, logged := connectFailureLevel(c.ctx, c.err)

			// Then
			assert.Equal(t, c.want, level)
			assert.Equal(t, c.logged, logged)
		})
	}
}

// offeredConnector is a provider's client an administrator set up. The test
// ends before any call to the provider.
type offeredConnector struct{ connectedaccount.Connector }

func (offeredConnector) Configured() bool { return true }

// A failure of amplop's own is what the callback returns after the client
// left, so the kit logs it, and not the leaving in its place. A server test
// could meet both only by a race: once the client left, each step ends with
// the request's context, before it can fail by itself.
func TestFinishGoogleConnectClientLeft(t *testing.T) {
	// Given
	down := errors.New("database down")
	handler := connectedAccountHandler{
		accounts: connectedaccount.New(nil, nil, offeredConnector{}, nil),
		lookup: func(context.Context, sensitive.Text) (httpapi.Caller, bool, error) {
			return httpapi.Caller{}, false, down
		},
		logger: discard,
	}
	left, leave := context.WithCancel(t.Context())
	leave()

	// When
	_, err := handler.handleFinishGoogleConnect(left, &googleCallbackInput{secret: sensitive.NewText("secret")})

	// Then
	require.ErrorIs(t, err, down)
}
