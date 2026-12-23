package google

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"

	"golang.org/x/oauth2"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider"
)

// reasonFailedPrecondition is the reason Gmail gives, with a 400, for a
// Google account that has no Gmail ("Mail service not enabled").
//
// NOTE: neither Gmail's client nor googleapi exports it;
// [googleapi.ErrorItem.Reason] is a plain string.
const reasonFailedPrecondition = "failedPrecondition"

// gmailUser is the userId of every Gmail call: Gmail's special value for
// the account the access token reaches (Gmail API reference, users).
const gmailUser = "me"

// Profile returns the Gmail mailbox accessToken reaches, from
// users.getProfile. It returns an error wrapping [connectedaccount.ErrNoGmail]
// when the Google account has no Gmail.
func (c *Client) Profile(ctx context.Context, accessToken connectedaccount.AccessToken) (connectedaccount.Profile, error) {
	service, err := c.gmail(ctx, accessToken)
	if err != nil {
		return connectedaccount.Profile{}, err
	}
	profile, err := service.Users.GetProfile(gmailUser).Context(ctx).Do()
	if noGmail(err) {
		return connectedaccount.Profile{}, fmt.Errorf("%w: %w", connectedaccount.ErrNoGmail, redactGmail(err))
	}
	if err != nil {
		return connectedaccount.Profile{}, redactGmail(err)
	}
	return connectedaccount.Profile{Email: profile.EmailAddress}, nil
}

// gmail returns a Gmail client that sends accessToken with every request,
// over [Client.authorized]'s HTTP client, reading at most
// [maxResponseBytes] of each answer.
func (c *Client) gmail(ctx context.Context, accessToken connectedaccount.AccessToken) (*gmail.Service, error) {
	return c.gmailCapped(ctx, accessToken, maxResponseBytes)
}

// gmailCapped returns a Gmail client as [Client.gmail] does, reading at
// most limit bytes of each answer.
func (c *Client) gmailCapped(ctx context.Context, accessToken connectedaccount.AccessToken, limit int64) (*gmail.Service, error) {
	// The endpoint is always set, so no environment setting the Google client
	// reads, e.g. GOOGLE_CLOUD_UNIVERSE_DOMAIN, can send the token elsewhere,
	// and so is a logger that drops everything: with
	// GOOGLE_SDK_GO_LOGGING_LEVEL=debug the client's own logger writes each
	// request's body, a whole message for messages.send, to stderr.
	service, err := gmail.NewService(ctx, option.WithHTTPClient(c.authorized(accessToken, limit)), option.WithEndpoint(c.gmailURL),
		option.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		return nil, fmt.Errorf("gmail client: %w", err)
	}
	return service, nil
}

// authorized returns an HTTP client that sends accessToken with every
// request, over the client's own transport, so with its deadline, reads at
// most limit bytes of each answer, and reports accessToken refused when
// Gmail answers 401.
func (c *Client) authorized(accessToken connectedaccount.AccessToken, limit int64) *http.Client {
	return &http.Client{
		Transport: refusalTransport{
			base: &oauth2.Transport{
				Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: accessToken.Reveal()}),
				Base:   cappedTransport{base: c.http.Transport, limit: limit},
			},
			refused: accessToken.Refused,
		},
		CheckRedirect: c.http.CheckRedirect,
	}
}

// refusalTransport sends requests over base and calls refused when an
// answer is 401: Gmail no longer accepts the access token, e.g. once the
// member revoked amplop's access (Gmail's "Resolve errors" guide).
type refusalTransport struct {
	base    http.RoundTripper
	refused func()
}

// RoundTrip sends req over the base transport and returns its answer and
// error as they are, after calling refused for a 401.
func (t refusalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(req)
	if err == nil && res.StatusCode == http.StatusUnauthorized {
		t.refused()
	}
	return res, err
}

// noGmail reports whether err is Gmail's answer for a Google account without
// Gmail, e.g. a Workspace user whose administrator turned Gmail off.
func noGmail(err error) bool {
	refused, ok := errors.AsType[*googleapi.Error](err)
	if !ok || refused.Code != http.StatusBadRequest {
		return false
	}
	return slices.ContainsFunc(refused.Errors, func(item googleapi.ErrorItem) bool {
		return item.Reason == reasonFailedPrecondition
	})
}

// errGmailAnswer stands in for an answer from Gmail that could not be read.
var errGmailAnswer = errors.New("gmail api: unreadable answer")

// redactGmail returns err, from the Gmail API, without the text of Gmail's
// answer, for the same reason as [redactToken]: an error answer as only its
// HTTP status and reason codes ([refusalText]), a 401 wrapping
// [provider.ErrAccessTokenRefused], and an answer that could not be decoded
// as [errGmailAnswer], since a decoding error can quote it. A transport
// error keeps its operation and amplop's own request URL, and its cause
// only when that cannot hold the answer: the context ending, a timeout, or
// a network failure. The context's own error, which callers compare, is
// returned as it is, and so is [retry]'s [provider.ErrBusy], already
// redacted.
//
// NOTE: net/http also reports an answer it cannot parse, e.g. a malformed
// Content-Length or Location, as a [*url.Error] whose cause quotes it.
func redactGmail(err error) error {
	if err == nil || errors.Is(err, provider.ErrBusy) {
		return err
	}
	if refused, ok := errors.AsType[*googleapi.Error](err); ok {
		// Gmail no longer accepts the access token ("Resolve errors", 401
		// errors); refusalTransport has already reported it.
		if refused.Code == http.StatusUnauthorized {
			return fmt.Errorf("%w: %s", provider.ErrAccessTokenRefused, refusalText(refused))
		}
		return errors.New(refusalText(refused))
	}
	if failed, ok := errors.AsType[*url.Error](err); ok {
		return &url.Error{Op: failed.Op, URL: failed.URL, Err: transportCause(failed.Err)}
	}
	// NOTE: when the context has ended, Google's client returns the
	// context's error in place of the transport's (gensupport's send).
	return transportCause(err)
}

// refusalText returns what a log may hold of refused, an error answer from
// the Gmail API: its HTTP status and each reason code in it, e.g.
// "gmail api: 403 dailyLimitExceeded".
func refusalText(refused *googleapi.Error) string {
	text := fmt.Sprintf("gmail api: %d", refused.Code)
	for _, item := range refused.Errors {
		text += " " + item.Reason
	}
	return text
}

// transportCause returns cause, a transport failure or the context's
// error, when it cannot hold Gmail's answer, [errResponseTooLarge] for an
// answer past the cap, and [errGmailAnswer] otherwise.
func transportCause(cause error) error {
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	// amplop's own cap, which quotes nothing; a caller compares it.
	if errors.Is(cause, errResponseTooLarge) {
		return errResponseTooLarge
	}
	if _, ok := errors.AsType[*net.OpError](cause); ok {
		return cause
	}
	if timeout, ok := errors.AsType[net.Error](cause); ok && timeout.Timeout() {
		return cause
	}
	return errGmailAnswer
}

// maxResponseBytes bounds one Gmail answer but a message's content, amplop's
// choice: far past a page of IDs or history, or a message's metadata,
// while a sender's oversized headers stop here rather than in memory.
const maxResponseBytes = 4 << 20

// errResponseTooLarge means a Gmail answer passed its cap.
var errResponseTooLarge = errors.New("gmail answer is too large")

// cappedTransport sends requests over base and returns answers whose body
// reads [errResponseTooLarge] past limit bytes.
type cappedTransport struct {
	base  http.RoundTripper
	limit int64
}

// RoundTrip sends req over the base transport and returns its answer with
// a body that reads [errResponseTooLarge] past t's limit, or the base
// transport's error.
func (t cappedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	res.Body = &cappedBody{ReadCloser: res.Body, left: t.limit}
	return res, nil
}

// cappedBody reads its body until left runs out, then returns
// [errResponseTooLarge] if any byte remains.
type cappedBody struct {
	io.ReadCloser
	left int64
}

// Read reads into p, at most what is left, and returns how many bytes it
// read and the body's error, or [errResponseTooLarge] once a byte remains
// past the cap.
func (b *cappedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		var probe [1]byte
		n, err := b.ReadCloser.Read(probe[:])
		if n > 0 {
			return 0, errResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	return n, err
}
