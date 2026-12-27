package mailapi

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/provider"
)

// Each failure to read a message's content is its own problem, and a busy
// provider's says when to try again.
func TestMessageContentProblem(t *testing.T) {
	for name, c := range map[string]struct {
		err        error
		status     int
		problem    string
		retryAfter string
	}{
		"not the member's":     {messagecontent.ErrMessageNotFound, http.StatusNotFound, messageNotFoundType, ""},
		"gone at the provider": {messagecontent.ErrGone, http.StatusNotFound, messageNotFoundType, ""},
		"account gone":         {connectedaccount.ErrNotFound, http.StatusNotFound, messageNotFoundType, ""},
		"no such part":         {messagecontent.ErrPartNotFound, http.StatusNotFound, messagePartNotFoundType, ""},
		"member deactivated":   {connectedaccount.ErrDeactivated, http.StatusUnauthorized, problemType(t, httpapi.Unauthenticated()), ""},
		"Gmail not configured": {provider.ErrNotConfigured, http.StatusConflict, gmailNotConfiguredType, ""},
		"needs reconnect":      {connectedaccount.ErrNeedsReconnect, http.StatusConflict, accountNeedsReconnectType, ""},
		"token unreadable":     {connectedaccount.ErrTokenUnreadable, http.StatusConflict, accountNeedsReconnectType, ""},
		"too large":            {messagecontent.ErrTooLarge, http.StatusBadGateway, messageUnreadableType, ""},
		"unreadable":           {messagecontent.ErrUnreadable, http.StatusBadGateway, messageUnreadableType, ""},
		"too many parts":       {messagecontent.ErrTooManyParts, http.StatusBadGateway, messageUnreadableType, ""},
		"provider busy":        {provider.ErrBusy, http.StatusServiceUnavailable, mailProviderBusyType, "30"},
		"access token refused": {provider.ErrAccessTokenRefused, http.StatusServiceUnavailable, mailProviderBusyType, "30"},
		"token refresh failed": {connectedaccount.ErrRefreshFailed, http.StatusServiceUnavailable, mailProviderBusyType, "30"},
		"credential changed":   {connectedaccount.ErrCredentialChanged, http.StatusServiceUnavailable, mailProviderBusyType, "30"},
		// The kit, not the mapping, sets this one's Retry-After.
		"amplop out of time": {provider.ErrOwnStepOutOfTime, http.StatusServiceUnavailable, problemType(t, httpapi.ServiceBusy(provider.ErrOwnStepOutOfTime)), ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := messageContentProblem(c.err)

			assert.Equal(t, c.problem, problemType(t, got))
			var status huma.StatusError
			require.ErrorAs(t, got, &status)
			assert.Equal(t, c.status, status.GetStatus())
			var headers huma.HeadersError
			if c.retryAfter == "" {
				assert.NotErrorAs(t, got, &headers)
				return
			}
			require.ErrorAs(t, got, &headers)
			assert.Equal(t, c.retryAfter, headers.GetHeaders().Get(httpapi.RetryAfterHeader))
		})
	}
}

// problemType returns the problem type err carries.
func problemType(t *testing.T, err error) string {
	t.Helper()
	var problem *httpapi.Problem
	require.ErrorAs(t, err, &problem)
	return problem.Type
}

func TestPartPathText(t *testing.T) {
	for text, path := range map[string][]int{"0": {}, "0.1": {1}, "0.1.0.12": {1, 0, 12}} {
		assert.Equal(t, text, partPathText(path))
		assert.Equal(t, path, parsePartPath(partPlace(text)))
	}
}

// The schema takes the deepest and the widest place that
// [messagecontent.MaxParts] parts allow, and no index of four digits.
func TestPartPlace(t *testing.T) {
	schema := partPlace("").Schema(nil)
	pattern := regexp.MustCompile(schema.Pattern)
	deepest := partPathText(make([]int, messagecontent.MaxParts-1))

	assert.Len(t, deepest, *schema.MaxLength)
	assert.Regexp(t, pattern, deepest)
	// The top part and one under it leave the last index two below.
	assert.Regexp(t, pattern, partPathText([]int{messagecontent.MaxParts - 2}))
	assert.NotRegexp(t, pattern, partPathText([]int{messagecontent.MaxParts}))
}
