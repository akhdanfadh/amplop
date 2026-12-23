package passwordreset

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/duration"
	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

const (
	linkPurpose = "password reset link"
	linkSubject = "Reset your amplop password"
)

// errLinkNotSent means a reset link's send failed in a way worth retrying.
// It carries only where the send failed, never the server's reply.
var errLinkNotSent = errors.New("password reset link not sent")

// LinkState is what [Storage.CreatePasswordResetLink] reads under the
// account's lock.
type LinkState struct {
	Email     string      // the account's email
	Verified  bool        // the account proved control of its email
	LinksSent []time.Time // when links were saved for the account, within the longest window
}

// errNotEligible means the account may not get a link now: its email is
// unverified, or it is over its limits.
var errNotEligible = errors.New("account may not get a password reset link")

// SendLink saves and mails a link for the request with attemptID to the
// account with userID, the zero ID for none, when it exists, is active, has
// a verified email, and is under its limits, and returns [OutcomeSent];
// otherwise it saves and sends nothing and returns [OutcomeNotEligible]. A
// send that retrying cannot fix returns its outcome, e.g.
// [OutcomeNotConfigured]. It returns storage's error, or an error wrapping
// errLinkNotSent for a send worth retrying, such as an unconfirmed one. Each
// call saves a new link, which counts toward the account's limits, so a
// retry may deliver a second working link.
func (s *Service) SendLink(ctx context.Context, attemptID int64, userID memberid.ID) (Outcome, error) {
	// 1. Make the secret before storage takes the account's lock.
	secret, hash := randomsecret.New()

	var link Link
	since := s.now().UTC().Add(-attemptRetention)
	err := s.storage.CreatePasswordResetLink(ctx, attemptID, userID, since, func(state LinkState) (Link, error) {
		// 2. Under the account's lock, refuse unless the account may reset
		// and is under its limits.
		now := s.now().UTC()
		if !state.Verified || attemptlimit.Wait(state.LinksSent, now, linkBurstLimit, linkDailyLimit) > 0 {
			return Link{}, errNotEligible
		}
		link = Link{TokenHash: hash, Email: state.Email, CreatedAt: now, ExpiresAt: now.Add(LinkLifetime)}
		return link, nil
	})
	// No account, a deactivated one, and one that may not get a link now end
	// the same way, and send nothing.
	if errors.Is(err, account.ErrUserNotFound) || errors.Is(err, errNotEligible) {
		return OutcomeNotEligible, nil
	}
	if err != nil {
		return "", err
	}

	// 3. Mail the link once it is saved, and turn a failure retrying cannot
	// fix into an outcome. A failed send keeps its link: a timed-out
	// message may still arrive, and no one else holds the secret.
	_, err = s.mail.Send(ctx, systememail.Outgoing{
		Purpose: linkPurpose, To: link.Email, Subject: linkSubject, Body: s.linkBody(secret), Private: true,
	})
	return sendOutcome(err, errLinkNotSent)
}

// linkBody returns the plain-text email that carries secret in its link.
func (s *Service) linkBody(secret sensitive.Text) sensitive.Text {
	link := *s.publicURL
	link.Path = resetPath
	// The secret goes in the fragment, which browsers never send to a
	// server, so it stays out of request logs, proxies, and Referer headers.
	// The web app finds it by the name secret= and takes it out of the
	// address at start, leaving any other fragment.
	link.Fragment = "secret=" + secret.Reveal()
	return sensitive.NewText("Someone asked to reset the password of your amplop account at " + s.publicURL.String() + ".\n\n" +
		"To choose a new password, open this link:\n\n" +
		link.String() + "\n\n" +
		"The link expires in " + duration.Words(LinkLifetime) + ". If you didn't ask for this, you can ignore this email. Your password stays the same unless the link is used.\n")
}
