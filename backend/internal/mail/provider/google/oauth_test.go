package google

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/microtime"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

func TestAuthCodeURL(t *testing.T) {
	base, err := url.Parse("http://127.0.0.1:4000")
	require.NoError(t, err)
	client := New(Settings{ClientID: testClientID, ClientSecret: sensitive.NewText(testSecret), RedirectURL: testRedirect, BaseURL: base}, microtime.Now)

	consentURL, err := url.Parse(client.AuthCodeURL(sensitive.NewText("state-1"), sensitive.NewText("verifier-1")))
	require.NoError(t, err)

	assert.Equal(t, "http://127.0.0.1:4000/o/oauth2/v2/auth", consentURL.Scheme+"://"+consentURL.Host+consentURL.Path)
	query := consentURL.Query()
	assert.Equal(t, testClientID, query.Get("client_id"))
	assert.Equal(t, testRedirect, query.Get("redirect_uri"))
	assert.Equal(t, "code", query.Get("response_type"))
	assert.Equal(t, "openid email https://www.googleapis.com/auth/gmail.modify", query.Get("scope"))
	assert.Equal(t, "state-1", query.Get("state"))
	assert.Equal(t, "offline", query.Get("access_type"))
	assert.Equal(t, "consent", query.Get("prompt"))
	assert.Equal(t, "S256", query.Get("code_challenge_method"))
	assert.Equal(t, oauth2.S256ChallengeFromVerifier("verifier-1"), query.Get("code_challenge"))
}

// Without a base URL the client uses Google's own consent page.
func TestAuthCodeURLGoogle(t *testing.T) {
	client := New(Settings{ClientID: testClientID, ClientSecret: sensitive.NewText(testSecret), RedirectURL: testRedirect}, microtime.Now)

	consentURL, err := url.Parse(client.AuthCodeURL(sensitive.NewText("state-1"), sensitive.NewText("verifier-1")))
	require.NoError(t, err)

	assert.Equal(t, "https://accounts.google.com/o/oauth2/v2/auth", consentURL.Scheme+"://"+consentURL.Host+consentURL.Path)
}

func TestExchange(t *testing.T) {
	e, client := startEmulator(t)
	code, verifier := consent(t, e, client, "alex@example.com")

	grant, err := client.Exchange(t.Context(), code, verifier)
	require.NoError(t, err)

	assert.NotEmpty(t, grant.RefreshToken)
	assert.NotEmpty(t, grant.AccessToken.Reveal())
	assert.Equal(t, alexSubject, grant.Identity.Subject)
	assert.Equal(t, "alex@example.com", grant.Identity.Email)
	assert.True(t, grant.EmailVerified)
	assert.True(t, grant.GmailGranted)
}

func TestExchangeUnverified(t *testing.T) {
	e, client := startEmulator(t)
	code, verifier := consent(t, e, client, "unverified@example.com")

	grant, err := client.Exchange(t.Context(), code, verifier)
	require.NoError(t, err)

	assert.False(t, grant.EmailVerified)
}

// Google refuses a code sent with another verifier, so a code taken from
// the browser alone is useless.
func TestExchangeWrongVerifier(t *testing.T) {
	e, client := startEmulator(t)
	code, _ := consent(t, e, client, "alex@example.com")
	other, _ := randomsecret.New()

	_, err := client.Exchange(t.Context(), code, other)

	var refused *tokenRefusal
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "invalid_grant", refused.code)
	assert.Equal(t, http.StatusBadRequest, refused.status)
}

func TestExchangeGmailUnticked(t *testing.T) {
	now := testNow
	client := stubGoogle(t, now, func(issuer string) map[string]any {
		response := tokenResponse(t, alexClaims(issuer, now, nil))
		response["scope"] = "openid email"
		return response
	})

	grant, err := client.Exchange(t.Context(), sensitive.NewText("code-1"), sensitive.NewText("verifier-1"))
	require.NoError(t, err)

	assert.False(t, grant.GmailGranted)
}

func TestExchangeNoRefreshToken(t *testing.T) {
	now := testNow
	client := stubGoogle(t, now, func(issuer string) map[string]any {
		response := tokenResponse(t, alexClaims(issuer, now, nil))
		delete(response, "refresh_token")
		return response
	})

	grant, err := client.Exchange(t.Context(), sensitive.NewText("code-1"), sensitive.NewText("verifier-1"))
	require.NoError(t, err)

	assert.Empty(t, grant.RefreshToken)
}

func TestExchangeNoIDToken(t *testing.T) {
	now := testNow
	client := stubGoogle(t, now, func(issuer string) map[string]any {
		response := tokenResponse(t, alexClaims(issuer, now, nil))
		delete(response, "id_token")
		return response
	})

	_, err := client.Exchange(t.Context(), sensitive.NewText("code-1"), sensitive.NewText("verifier-1"))

	require.ErrorIs(t, err, errNoIDToken)
}

// A refusal from the token endpoint keeps its status and code, and none of
// the body, which may be any page.
func TestExchangeRefusalRedacted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "<html>secret page body</html>", http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := New(Settings{ClientID: testClientID, ClientSecret: sensitive.NewText(testSecret), RedirectURL: testRedirect, BaseURL: base}, microtime.Now)

	_, err = client.Exchange(t.Context(), sensitive.NewText("code-1"), sensitive.NewText("verifier-1"))

	var refused *tokenRefusal
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, http.StatusBadGateway, refused.status)
	assert.NotContains(t, err.Error(), "secret page body")
}

// rawAnswer starts a server that answers every request with the bytes of
// answer, whatever they are, and closes the connection. It returns a client
// pointed at it.
func rawAnswer(t *testing.T, answer string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A connection closed with the request still unread is reset, which
		// could lose the answer.
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		_, _ = conn.Write([]byte(answer))
		_ = conn.Close()
	}))
	t.Cleanup(server.Close)
	return clientAt(t, server.URL)
}

// clientAt returns a client pointed at address, a server on this machine.
func clientAt(t *testing.T, address string) *Client {
	t.Helper()
	base, err := url.Parse(address)
	require.NoError(t, err)
	return New(Settings{ClientID: testClientID, ClientSecret: sensitive.NewText(testSecret), RedirectURL: testRedirect, BaseURL: base}, microtime.Now)
}

// tokenCalls are the calls to Google's token and revocation endpoints, whose
// errors reach the logs.
var tokenCalls = map[string]func(context.Context, *Client) error{
	"exchange": func(ctx context.Context, client *Client) error {
		_, err := client.Exchange(ctx, sensitive.NewText("code-1"), sensitive.NewText("verifier-1"))
		return err
	},
	"refresh": func(ctx context.Context, client *Client) error {
		_, err := client.Refresh(ctx, sensitive.NewText("refresh-1"))
		return err
	},
	"revoke": func(ctx context.Context, client *Client) error {
		return client.Revoke(ctx, sensitive.NewText("refresh-1"))
	},
}

// An answer that cannot be read fails the call without quoting it, though
// the errors of net/http and x/oauth2 do.
func TestTokenAnswerUnusable(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		// quoted is the part of answer the library's error quotes.
		quoted string
		calls  []string
	}{
		"malformed header":   {"HTTP/1.1 200 OK\r\nprivate-marker\r\n\r\n", "private-marker", []string{"exchange", "refresh", "revoke"}},
		"bad content length": {"HTTP/1.1 200 OK\r\nContent-Length: private-marker\r\n\r\n", "private-marker", []string{"exchange", "refresh", "revoke"}},
		// A revocation's answer is its status alone.
		"malformed form": {"HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nConnection: close\r\n\r\nprivate%-marker", "%-m", []string{"exchange", "refresh"}},
	} {
		for _, call := range c.calls {
			t.Run(name+", "+call, func(t *testing.T) {
				// Given a server whose answer cannot be read.
				client := rawAnswer(t, c.answer)

				// When amplop asks it.
				err := tokenCalls[call](t.Context(), client)

				// Then the error says so, and holds none of the answer.
				require.ErrorIs(t, err, errTokenAnswer)
				assert.NotContains(t, err.Error(), c.quoted)
			})
		}
	}
}

// An answer is read up to a cap, and what follows it is left unread.
func TestTokenAnswerCapped(t *testing.T) {
	// Given a token padded with spaces past the cap, on a connection that
	// closes before the end its header names.
	body := `{"access_token":"access-2","token_type":"Bearer","expires_in":3600}` + strings.Repeat(" ", maxTokenAnswer)
	client := rawAnswer(t, fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body)+1, body))

	// When amplop asks for it.
	renewal, err := client.Refresh(t.Context(), sensitive.NewText("refresh-1"))

	// Then it has the token, and never met the missing end.
	require.NoError(t, err)
	assert.Equal(t, "access-2", renewal.AccessToken.Reveal())
}

// A failure that is not an answer stays what it is, for the callers that
// compare it and for the log, also when it comes in the middle of an answer.
func TestTokenCallFailureKept(t *testing.T) {
	for call, run := range tokenCalls {
		t.Run("connection refused, "+call, func(t *testing.T) {
			// Given a server that is gone.
			server := httptest.NewServer(http.NotFoundHandler())
			client := clientAt(t, server.URL)
			server.Close()

			// When amplop asks it.
			err := run(t.Context(), client)

			// Then the error is the network's.
			require.ErrorIs(t, err, syscall.ECONNREFUSED)
		})

		t.Run("closed without an answer, "+call, func(t *testing.T) {
			// Given a server that closes the connection.
			client := rawAnswer(t, "")

			// When amplop asks it.
			err := run(t.Context(), client)

			// Then the error says that the answer ended.
			require.ErrorIs(t, err, io.EOF)
		})

		t.Run("certificate not trusted, "+call, func(t *testing.T) {
			// Given a server whose certificate this machine does not trust.
			server := httptest.NewUnstartedServer(http.NotFoundHandler())
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			server.StartTLS()
			t.Cleanup(server.Close)
			client := clientAt(t, server.URL)

			// When amplop asks it.
			err := run(t.Context(), client)

			// Then the error names the certificate's fault.
			var refused *tls.CertificateVerificationError
			require.ErrorAs(t, err, &refused)
		})

		t.Run("cancelled, "+call, func(t *testing.T) {
			// Given a context its owner cancelled.
			client := rawAnswer(t, "")
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			// When amplop asks.
			err := run(ctx, client)

			// Then the error is the context's.
			require.ErrorIs(t, err, context.Canceled)
		})
	}

	// A revocation reads no more of a 200 than its status.
	for _, call := range []string{"exchange", "refresh"} {
		t.Run("closed midway, "+call, func(t *testing.T) {
			// Given a server that closes the connection midway.
			client := rawAnswer(t, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")

			// When amplop asks it.
			err := tokenCalls[call](t.Context(), client)

			// Then the error says that the answer ended early.
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})
	}
}

func TestRefresh(t *testing.T) {
	e, client := startEmulator(t)
	code, verifier := consent(t, e, client, "alex@example.com")
	grant, err := client.Exchange(t.Context(), code, verifier)
	require.NoError(t, err)

	renewal, err := client.Refresh(t.Context(), grant.RefreshToken)
	require.NoError(t, err)

	assert.Empty(t, renewal.RefreshToken, "Google kept the refresh token")
	assert.False(t, renewal.Expiry.IsZero(), "Google says when the access token expires")
	profile, err := client.Profile(t.Context(), renewal.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, "alex@example.com", profile.Email)
}

func TestRefreshRevoked(t *testing.T) {
	e, client := startEmulator(t)
	code, verifier := consent(t, e, client, "alex@example.com")
	grant, err := client.Exchange(t.Context(), code, verifier)
	require.NoError(t, err)
	e.Revoke(t, grant.RefreshToken.Reveal())

	_, err = client.Refresh(t.Context(), grant.RefreshToken)

	require.ErrorIs(t, err, connectedaccount.ErrRefreshRefused)
}

// stubRefresh starts a token endpoint that answers every request with
// status and body, and returns a client pointed at it, whose clock reads
// testNow.
func stubRefresh(t *testing.T, status int, body map[string]any) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	require.NoError(t, err)
	return New(Settings{ClientID: testClientID, ClientSecret: sensitive.NewText(testSecret), RedirectURL: testRedirect, BaseURL: base}, func() time.Time { return testNow })
}

// A renewed access token expires expires_in after the client's clock read
// when it asked, not after the real time.
func TestRefreshExpiry(t *testing.T) {
	client := stubRefresh(t, http.StatusOK, map[string]any{
		"access_token": "access-2", "token_type": "Bearer", "expires_in": 3599,
	})

	renewal, err := client.Refresh(t.Context(), sensitive.NewText("refresh-1"))
	require.NoError(t, err)

	assert.Equal(t, testNow.Add(3599*time.Second), renewal.Expiry)
}

func TestRefreshReplacement(t *testing.T) {
	client := stubRefresh(t, http.StatusOK, map[string]any{
		"access_token": "access-2", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "refresh-2",
	})

	renewal, err := client.Refresh(t.Context(), sensitive.NewText("refresh-1"))
	require.NoError(t, err)

	assert.Equal(t, "access-2", renewal.AccessToken.Reveal())
	assert.Equal(t, "refresh-2", renewal.RefreshToken.Reveal())
}

// The same refresh token sent back is no replacement.
func TestRefreshSameToken(t *testing.T) {
	client := stubRefresh(t, http.StatusOK, map[string]any{
		"access_token": "access-2", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "refresh-1",
	})

	renewal, err := client.Refresh(t.Context(), sensitive.NewText("refresh-1"))
	require.NoError(t, err)

	assert.Empty(t, renewal.RefreshToken)
}

// Only invalid_grant is something the member's reconnect mends; the rest,
// e.g. a wrong client secret or Google failing, would mark every account,
// and an administrator's block outlasts any reconnect.
func TestRefreshOtherRefusals(t *testing.T) {
	tests := []struct {
		name   string
		status int
		code   string
	}{
		{"wrong client", http.StatusUnauthorized, "invalid_client"},
		{"grant type not allowed", http.StatusUnauthorized, "unauthorized_client"},
		{"client deleted", http.StatusUnauthorized, "deleted_client"},
		{"administrator block", http.StatusBadRequest, "admin_policy_enforced"},
		{"google failing", http.StatusServiceUnavailable, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := stubRefresh(t, test.status, map[string]any{"error": test.code, "error_description": "secret page body"})

			_, err := client.Refresh(t.Context(), sensitive.NewText("refresh-1"))

			var refused *tokenRefusal
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, test.status, refused.status)
			require.NotErrorIs(t, err, connectedaccount.ErrRefreshRefused)
			assert.NotContains(t, err.Error(), "secret page body")
		})
	}
}

// A revoked refresh token is refused afterwards, and revoking it again
// still succeeds.
func TestRevoke(t *testing.T) {
	e, client := startEmulator(t)
	code, verifier := consent(t, e, client, "alex@example.com")
	grant, err := client.Exchange(t.Context(), code, verifier)
	require.NoError(t, err)

	require.NoError(t, client.Revoke(t.Context(), grant.RefreshToken))

	_, err = client.Refresh(t.Context(), grant.RefreshToken)
	require.ErrorIs(t, err, connectedaccount.ErrRefreshRefused)
	require.NoError(t, client.Revoke(t.Context(), grant.RefreshToken))
}

// stubRevoke starts a revocation endpoint that answers every request with
// status and body, and records the last request's query and form. It
// returns a client pointed at it.
func stubRevoke(t *testing.T, status int, body map[string]any) (*Client, *http.Request) {
	t.Helper()
	got := &http.Request{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth2/revoke" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		*got = *r
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	require.NoError(t, err)
	return New(Settings{ClientID: testClientID, ClientSecret: sensitive.NewText(testSecret), RedirectURL: testRedirect, BaseURL: base}, microtime.Now), got
}

// The token travels in the body, never the URL.
func TestRevokeSendsTokenInBody(t *testing.T) {
	client, got := stubRevoke(t, http.StatusOK, map[string]any{})

	require.NoError(t, client.Revoke(t.Context(), sensitive.NewText("refresh-1")))

	assert.Equal(t, "refresh-1", got.PostForm.Get("token"))
	assert.Empty(t, got.URL.RawQuery)
}

// Google answers 400 invalid_token for a token it no longer knows, which
// is as good as revoked.
func TestRevokeUnknownToken(t *testing.T) {
	client, _ := stubRevoke(t, http.StatusBadRequest, map[string]any{"error": "invalid_token", "error_description": "Token expired or revoked"})

	require.NoError(t, client.Revoke(t.Context(), sensitive.NewText("refresh-1")))
}

// Any other refusal fails with its status and code, and none of the body.
func TestRevokeRefused(t *testing.T) {
	tests := []struct {
		name   string
		status int
		code   string
	}{
		{"bad request", http.StatusBadRequest, "invalid_request"},
		{"google failing", http.StatusServiceUnavailable, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, _ := stubRevoke(t, test.status, map[string]any{"error": test.code, "error_description": "secret page body"})

			err := client.Revoke(t.Context(), sensitive.NewText("refresh-1"))

			var refused *tokenRefusal
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, test.status, refused.status)
			assert.Equal(t, test.code, refused.code)
			assert.NotContains(t, err.Error(), "secret page body")
			assert.NotContains(t, err.Error(), "refresh-1")
		})
	}
}
