package passwordreset

import (
	"context"
	"crypto/sha256"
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

// savedLink is a reset link that is saved and whose send no mail server has
// confirmed.
type savedLink struct {
	email  string            // the account's email when the link was saved
	secret sensitive.Text    // what the link carries; only its hash is saved
	hash   [sha256.Size]byte // the saved hash of secret
}

// LinkTry returns the function the reset link job's step calls for each
// try, for the request with attemptID and the account with userID, 0 for
// none. The function saves a link, unless an earlier call of it did, and
// counts it toward the account's limits, when the account exists, is
// active, has a verified email, and is under its limits, and returns
// [OutcomeNotEligible] otherwise. It then mails the link; a later call mails
// the same link and counts nothing more, or returns [OutcomeLinkInvalid] once
// the link no longer works. It returns an error only for a failure worth
// retrying. Call LinkTry once per run of the step; the function is called
// once per try, never by two callers at once.
//
// DESIGN: the saved link lives in the returned function, not in the job's
// saved state: a job framework records a step's result, so the secret may
// not be one.
func (s *Service) LinkTry(attemptID int64, userID memberid.ID) func(context.Context) (Outcome, error) {
	var link *savedLink
	return func(ctx context.Context) (Outcome, error) {
		if link != nil {
			// The link may have stopped working since the last try, e.g. used for
			// a reset, when an unconfirmed send had arrived.
			err := s.checkLink(ctx, *link)
			if errors.Is(err, ErrLinkInvalid) {
				return OutcomeLinkInvalid, nil
			}
			if err != nil {
				return "", err
			}
			return s.mailLink(ctx, *link)
		}

		saved, err := s.saveLink(ctx, attemptID, userID)
		// No account, a deactivated one, and one that may not get a link now
		// end the same way, and send nothing.
		if errors.Is(err, account.ErrUserNotFound) || errors.Is(err, errNotEligible) {
			return OutcomeNotEligible, nil
		}
		if err != nil {
			return "", err
		}
		link = &saved
		return s.mailLink(ctx, saved)
	}
}

// saveLink saves a link for the request with attemptID to the account with
// userID, 0 for none, and counts it toward the account's limits, when the
// account exists, is active, has a verified email, and is under its limits.
// Otherwise it saves nothing. It returns storage's error unchanged, such as
// [account.ErrUserNotFound] for no active account, and errNotEligible for one
// that may not get a link now.
func (s *Service) saveLink(ctx context.Context, attemptID int64, userID memberid.ID) (savedLink, error) {
	secret, hash := randomsecret.New()

	var email string
	since := s.now().Add(-attemptRetention)
	err := s.storage.CreatePasswordResetLink(ctx, attemptID, userID, since, func(state LinkState) (Link, error) {
		// Under the account's lock, refuse unless the account may reset and is
		// under its limits.
		now := s.now()
		if !state.Verified || attemptlimit.Wait(state.LinksSent, now, linkBurstLimit, linkDailyLimit) > 0 {
			return Link{}, errNotEligible
		}
		email = state.Email
		return Link{TokenHash: hash, Email: email, CreatedAt: now, ExpiresAt: now.Add(LinkLifetime)}, nil
	})
	if err != nil {
		return savedLink{}, err
	}
	return savedLink{email: email, secret: secret, hash: hash}, nil
}

// checkLink returns [ErrLinkInvalid] unless [Service.Complete] would still
// accept link, which saveLink returned, and storage's error unchanged. It
// takes no lock, so link can stop working right after, as it can while it is
// being mailed.
func (s *Service) checkLink(ctx context.Context, link savedLink) error {
	state, err := s.storage.ReadPasswordReset(ctx, link.hash)
	if err != nil {
		return err
	}
	return checkCompletion(state, link.email, s.now())
}

// mailLink mails link, which saveLink returned, and returns
// [OutcomeSent]. A refused sign-in, any other refusal for good, and a send
// that retrying cannot fix return their outcome, e.g.
// [OutcomeNotConfigured]; a sign-in that cannot be made ends the same way.
// It returns an error wrapping errLinkNotSent for a send worth retrying,
// such as an unconfirmed one. Calling it again mails the same link and
// counts nothing.
func (s *Service) mailLink(ctx context.Context, link savedLink) (Outcome, error) {
	// A failure retrying cannot fix becomes an outcome. A failed send keeps
	// its link: a timed-out message may still arrive, and no one else holds
	// the secret.
	_, err := s.mail.Send(ctx, systememail.Outgoing{
		Purpose: linkPurpose, To: link.email, Subject: linkSubject, Body: s.linkBody(link.secret), Private: true,
	})
	if failed, ok := errors.AsType[*systememail.SendError](err); ok {
		switch {
		// A refused sign-in ends the job: providers lock an account after
		// repeated ones, and answer a throttled sign-in with a 4xx, so the
		// reply's code does not decide here. A server that refuses with a 4xx
		// and then goes silent reads as a timeout, which is still retried
		// (https://github.com/akhdanfadh/amplop/issues/182).
		case failed.Reason == systememail.ReasonAuth:
			return OutcomeSignInFailed, nil
		// A refusal for good gets the same answer again (RFC 5321, section
		// 4.2.1), and the member can ask again. The recipient's is
		// [systememail.SendOutcome]'s.
		case failed.Permanent && failed.Reason != systememail.ReasonRecipient:
			return OutcomeSendRefused, nil
		}
	}
	// README.md says why this job stops at more failures than SendOutcome.
	outcome, err := systememail.SendOutcome(err, errLinkNotSent)
	return Outcome(outcome), err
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
