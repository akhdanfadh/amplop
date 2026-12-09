// Package googleemulator runs the Google emulator for tests: Google OAuth
// and the Gmail API, built from google-emulator/ in the repository. A test
// program runs one container of it. Each [Start] starts an emulator of the
// test's own in that container, from the test's seed, so tests never share
// accounts or tokens, and puts a proxy of its own in front, where
// [Emulator.Hold] keeps a reply from reaching the client. Docker must be
// running; without it the tests fail rather than skip.
package googleemulator

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// requestTimeout bounds each request this package makes: to the control
// server, and those of [Emulator.Consent] and [Emulator.Revoke].
const requestTimeout = 10 * time.Second

// Seed is the emulator's starting state. It needs at least one client:
// without one the emulator checks no client ID, secret, or redirect URI.
type Seed struct {
	Users    []User
	Clients  []Client
	Labels   []Label
	Messages []Message
}

// User is one Google account with a Gmail mailbox.
type User struct {
	Email string
	Name  string
	// UID is the ID token's sub. Empty gets a random one.
	UID string
	// Unverified makes the ID token say email_verified false.
	Unverified bool
}

// Client is a registered OAuth client.
type Client struct {
	ID           string
	Secret       string
	RedirectURIs []string
}

// Label is a custom label in a seeded mailbox. A message's custom label
// ID that no Label names is made with the ID as its name.
type Label struct {
	ID      string
	Mailbox string // the email of the user it belongs to
	Name    string
}

// Message is one message in a seeded mailbox. Each header field is sent as
// written, so it may carry encoded words.
type Message struct {
	ID       string
	ThreadID string // empty gets one from the emulator
	Mailbox  string // the email of the user it belongs to
	From     string
	To       string // empty is the mailbox's own address
	Cc       string
	ReplyTo  string
	Subject  string
	Body     string // the text/plain body
	HTML     string // the text/html body
	// Raw is the whole message as sent (RFC 5322), whose attachments the
	// emulator serves by attachmentId; fields set above replace its own.
	Raw string
	// Snippet replaces the one the emulator derives from [Message.Body], e.g. with
	// HTML entities as Gmail sends them.
	Snippet string
	// LabelIDs nil is INBOX alone.
	LabelIDs []string
	// Received is Gmail's internalDate; zero is when the emulator starts.
	Received   time.Time
	MessageID  string
	InReplyTo  string
	References string
}

// messageConfig returns m as the emulator's config spells a message,
// leaving out what m leaves empty so the emulator fills it.
func messageConfig(m Message) map[string]any {
	labels := m.LabelIDs
	if labels == nil {
		labels = []string{"INBOX"}
	}
	to := m.To
	if to == "" {
		to = m.Mailbox
	}
	config := map[string]any{
		"id": m.ID, "user_email": m.Mailbox, "to": to, "from": m.From,
		"subject": m.Subject, "label_ids": labels,
	}
	optional := map[string]string{
		"thread_id": m.ThreadID, "cc": m.Cc, "reply_to": m.ReplyTo, "snippet": m.Snippet,
		"message_id": m.MessageID, "in_reply_to": m.InReplyTo, "references": m.References,
		"body_text": m.Body, "body_html": m.HTML,
	}
	if m.Raw != "" {
		config["raw"] = base64.URLEncoding.EncodeToString([]byte(m.Raw))
	}
	for key, value := range optional {
		if value != "" {
			config[key] = value
		}
	}
	if !m.Received.IsZero() {
		// Milliseconds since the epoch, as Gmail's internalDate.
		config["internal_date"] = strconv.FormatInt(m.Received.UnixMilli(), 10)
	}
	return config
}

// Emulator is a running emulator.
type Emulator struct {
	// BaseURL is the emulator's origin, e.g. http://127.0.0.1:41234: the
	// value for AMPLOP_GOOGLE_BASE_URL and the ID token's issuer.
	BaseURL *url.URL

	mu    sync.Mutex
	holds []*HeldReply // the holds no request has matched yet, oldest first
	// requests counts the requests the proxy took, by method and path.
	requests map[request]int
}

// request is one kind of request the proxy takes: a method and a path.
type request struct{ method, path string }

// Start starts an emulator with seed and stops it when the test ends. The
// first Start in a test program builds the image from google-emulator/
// and starts the program's container (see startContainer). It fails the
// test if seed has no client, the image does not build, the container
// does not start, or the emulator refuses seed.
func Start(t testing.TB, seed Seed) *Emulator {
	t.Helper()
	require.NotEmpty(t, seed.Clients, "a seed without a client turns off the emulator's client checks")
	c, err := programContainer()
	require.NoError(t, err, "start the Google emulator (is Docker running?)")

	// 1. Take the proxy's address. The emulator writes its base URL into
	// the ID token's iss and every address it hands out, so it must know
	// the address tests reach it at before it starts, while the proxy's
	// handler needs the started emulator's ID. NewUnstartedServer listens
	// at once and takes its handler later; NewTestServer has no loopback
	// address until it starts.
	proxy := httptest.NewUnstartedServer(nil)
	e := &Emulator{BaseURL: &url.URL{Scheme: "http", Host: proxy.Listener.Addr().String()}, requests: map[request]int{}}

	// 2. Start the emulator with that address.
	id, err := c.startEmulator(seed, e.BaseURL)
	if err != nil {
		proxy.Close()
		require.NoError(t, err, "start an emulator in the Google emulator's container")
	}
	t.Cleanup(func() {
		if err := c.stopEmulator(id); err != nil {
			t.Logf("stop the Google emulator: %v", err)
		}
	})

	// 3. Serve the proxy. Cleanups run last first, so it closes before the
	// emulator stops.
	proxy.Config.Handler = e.proxy(c.url, id)
	proxy.Start()
	t.Cleanup(proxy.Close)
	return e
}

// Consent does what a person does on Google's consent page for authURL, an
// authorization URL amplop built: it opens the page, picks the account with
// email, and agrees. It returns the redirect URL Google sends the browser
// back to, with code and state. It fails the test if authURL is not on
// the emulator, so a test never reaches Google, or if the emulator refuses
// the request, e.g. for an unregistered redirect URI.
func (e *Emulator) Consent(t testing.TB, authURL, email string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	require.Equal(t, e.BaseURL.Scheme+"://"+e.BaseURL.Host, parsed.Scheme+"://"+parsed.Host, "the authorization URL is not on the emulator")
	client := &http.Client{
		Timeout: requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// The page itself checks the client and redirect URI.
	page, err := client.Get(authURL)
	require.NoError(t, err)
	require.NoError(t, page.Body.Close())
	require.Equal(t, http.StatusOK, page.StatusCode, "the emulator refused the authorization request")

	query := parsed.Query()
	form := url.Values{"email": {email}}
	for _, name := range []string{"redirect_uri", "scope", "state", "nonce", "client_id", "code_challenge", "code_challenge_method"} {
		form.Set(name, query.Get(name))
	}
	resp, err := client.PostForm(e.BaseURL.JoinPath("/o/oauth2/v2/auth/callback").String(), form)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusFound, resp.StatusCode)

	location, err := resp.Location()
	require.NoError(t, err)
	return location
}

// Revoke revokes token at the emulator, as a member removing amplop's
// access in their Google account does, so Google then refuses it.
func (e *Emulator) Revoke(t testing.TB, token string) {
	t.Helper()
	client := &http.Client{Timeout: requestTimeout}
	resp, err := client.PostForm(e.BaseURL.JoinPath("/oauth2/revoke").String(), url.Values{"token": {token}})
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

// Requests returns how many requests with method and path, e.g. "POST"
// and "/oauth2/token", reached the emulator's proxy so far, held ones
// included. A test counts with it what amplop asked of Google, e.g. that
// a stopped account made no token request.
func (e *Emulator) Requests(method, path string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.requests[request{method, path}]
}

// seedConfig returns seed as emulate takes it, in the shape of amplop's
// development config.
func seedConfig(seed Seed) map[string]any {
	users := make([]map[string]any, 0, len(seed.Users))
	for _, u := range seed.Users {
		user := map[string]any{"email": u.Email, "name": u.Name, "email_verified": !u.Unverified}
		if u.UID != "" {
			user["uid"] = u.UID
		}
		users = append(users, user)
	}
	clients := make([]map[string]any, 0, len(seed.Clients))
	for _, c := range seed.Clients {
		clients = append(clients, map[string]any{
			"client_id": c.ID, "client_secret": c.Secret, "redirect_uris": c.RedirectURIs,
		})
	}
	labels := make([]map[string]any, 0, len(seed.Labels))
	for _, l := range seed.Labels {
		labels = append(labels, map[string]any{"id": l.ID, "user_email": l.Mailbox, "name": l.Name})
	}
	messages := make([]map[string]any, 0, len(seed.Messages))
	for _, m := range seed.Messages {
		messages = append(messages, messageConfig(m))
	}
	return map[string]any{"google": map[string]any{
		// Without it the emulator answers Gmail calls without checking the
		// access token, and revoking leaves the refresh token working.
		"strict_scopes": true,
		"users":         users,
		"oauth_clients": clients,
		"labels":        labels,
		"messages":      messages,
	}}
}
