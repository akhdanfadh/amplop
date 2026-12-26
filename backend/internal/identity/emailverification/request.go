package emailverification

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/duration"
	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// The limits on the links sent to one account, amplop's own choice: enough
// for a lost or slow email, too few to flood an inbox. Only the member, signed
// in, can use them up.
const (
	MaxBurstLinks = 3 // links in any BurstWindow
	BurstWindow   = 15 * time.Minute
	MaxDailyLinks = 10 // links in any DailyWindow
	DailyWindow   = 24 * time.Hour
)

// shortLimit and longLimit are the limits above, as [attemptlimit.Wait]
// counts them.
var (
	shortLimit = attemptlimit.Limit{Window: BurstWindow, Max: MaxBurstLinks}
	longLimit  = attemptlimit.Limit{Window: DailyWindow, Max: MaxDailyLinks}

	// linkLimits are both: what judges a link also says how long it counts,
	// so no limit can miss a link that expired too early.
	linkLimits = []attemptlimit.Limit{shortLimit, longLimit}
)

const (
	messagePurpose = "email verification"
	messageSubject = "Verify your email address for amplop"
)

var (
	// ErrAlreadyVerified means the user's address is already verified.
	ErrAlreadyVerified = errors.New("email address already verified")
	// ErrThrottled means the user has asked for too many links recently.
	ErrThrottled = errors.New("email verification links throttled")
)

// RequestState is what [Storage.RequestEmailVerification] reads under the
// user's lock.
type RequestState struct {
	Email       string
	Verified    bool
	SystemEmail *systememail.Record // nil: no settings are saved
	LinksSent   []time.Time         // when the links that still count were saved for the account
}

// Request saves a verification link for memberID's current address and emails
// it there. It returns the address. It returns account.ErrUserNotFound for
// a missing or deactivated account, [ErrAlreadyVerified], an
// [*attemptlimit.Error] wrapping [ErrThrottled], or
// [systememail.ErrNotConfigured] without saving or sending, and the error
// from [systememail.Service.Send] after saving.
func (s *Service) Request(ctx context.Context, memberID memberid.ID) (string, error) {
	// 1. Under the user's lock, refuse or save the link. Saving before
	// sending reserves the link, so it counts toward the throttle even when
	// the send fails after the server accepted it.
	secret, hash := randomsecret.New()
	var link Link
	err := s.storage.RequestEmailVerification(ctx, memberID, s.now(), func(state RequestState) (Link, attemptlimit.Span, error) {
		// Read under the user's lock, so a request that waited counts from now.
		now := s.now()
		wait := attemptlimit.Wait(state.LinksSent, now, linkLimits...)
		switch {
		case state.Verified:
			return Link{}, attemptlimit.Span{}, ErrAlreadyVerified
		case wait > 0:
			return Link{}, attemptlimit.Span{}, &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
		}
		// The settings are checked before the link is saved: a link no send
		// can follow would only use up the account's limits.
		if _, err := systememail.CheckSettings(state.SystemEmail, false); err != nil {
			return Link{}, attemptlimit.Span{}, err
		}
		link = Link{TokenHash: hash, Email: state.Email, CreatedAt: now, ExpiresAt: now.Add(LinkLifetime)}
		return link, attemptlimit.NewSpan(now, linkLimits...), nil
	})
	if err != nil {
		return "", err
	}

	// 2. Send the link.
	if _, err := s.mail.Send(ctx, systememail.Outgoing{
		Purpose: messagePurpose,
		To:      link.Email,
		Subject: messageSubject,
		Body:    s.messageBody(secret),
		Private: true,
	}); err != nil {
		return "", err
	}
	return link.Email, nil
}

// messageBody returns the plain-text email that carries secret in its link.
func (s *Service) messageBody(secret sensitive.Text) sensitive.Text {
	link := *s.publicURL
	link.Path = "/verify-email"
	// The secret goes in the fragment, which browsers never send to a
	// server, so it stays out of request logs, proxies, and Referer headers.
	// It still sits in the email, in the browser's history, and with any
	// service that rewrites links in mail. The web app finds it by the name
	// secret= and takes it out of the address at start, leaving any other
	// fragment.
	link.Fragment = "secret=" + secret.Reveal()
	return sensitive.NewText("Someone asked amplop at " + s.publicURL.String() + " to verify this email address.\n\n" +
		"To verify it, open this link and select Verify email:\n\n" +
		link.String() + "\n\n" +
		"The link expires in " + duration.Words(LinkLifetime) + ". If you didn't ask for this, you can ignore this email.\n")
}
