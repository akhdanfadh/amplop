package connectedaccount

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/encryption"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// An access token prints, logs, and encodes as a sensitive.Text does, so
// its own fields never show: every verb prints the placeholder, a log line
// shows it, and an encoder refuses the token, alone or in a job step's
// output.
func TestAccessTokenHidden(t *testing.T) {
	token := NewAccessToken("access-1")
	text := sensitive.NewText("access-1")
	var logged bytes.Buffer
	const verbs = "%v %+v %#v %s %q %x"

	slog.New(slog.NewJSONHandler(&logged, nil)).InfoContext(t.Context(), "step", "token", token)
	_, alone := json.Marshal(token)
	_, inside := json.Marshal(struct{ Token AccessToken }{token})

	assert.Equal(t, fmt.Sprintf(verbs, text, text, text, text, text, text), fmt.Sprintf(verbs, token, token, token, token, token, token))
	assert.NotContains(t, fmt.Sprintf("%+v", struct{ Token AccessToken }{token}), "access-1")
	assert.Contains(t, logged.String(), `"token":"`+fmt.Sprint(text)+`"`)
	require.Error(t, alone)
	require.Error(t, inside)
}

// A refusal reported late for an older access token leaves the newer one
// kept for the account: only the token the provider refused is dropped,
// so a job still holding the old one does not cost the others a trade.
func TestAccessTokenRefusedOlder(t *testing.T) {
	now := microtime.Now().UTC()
	service := New(nil, nil, nil, func() time.Time { return now })
	credential := encryption.SealedFrom("1", []byte("sealed"))
	older, newer := NewAccessToken("access-1"), NewAccessToken("access-2")
	service.keep(1, Renewal{AccessToken: newer, Expiry: now.Add(time.Hour)}, credential)

	service.refused(1, older)

	kept, ok := service.keptFor(1, credential)
	require.True(t, ok, "the newer token stays kept")
	assert.Equal(t, newer.Reveal(), kept.Reveal())
}
