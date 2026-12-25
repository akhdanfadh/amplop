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

// The reasons an account gets no link now. errOverLimits comes wrapped in an
// [*attemptlimit.Error] that says how long to wait.
var (
	errUnverified = errors.New("the account's email is not verified")
	errOverLimits = errors.New("the account is over its password reset link limits")
)

// LinkResult is how a try of the reset link job ended without an error.
type LinkResult struct {
	Outcome Outcome
	Wait    time.Duration // for [OutcomeOverLimits], until the account may get a link again
}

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
// active, has a verified email, and is under its limits, and otherwise
// returns the outcome that names which of these failed, e.g.
// [OutcomeOverLimits]. It then mails the link; a later call mails the same
// link and counts nothing more, or returns [OutcomeLinkInvalid] once the link
// no longer works. It returns an error only for a failure worth retrying.
// Call LinkTry once per run of the step; the function is called once per try,
// never by two callers at once.
//
// DESIGN: the saved link lives in the returned function, not in the job's
// saved state: a job framework records a step's result, so the secret may
// not be one.
func (s *Service) LinkTry(attemptID int64, userID memberid.ID) func(context.Context) (LinkResult, error) {
	var link *savedLink
	return func(ctx context.Context) (LinkResult, error) {
		if link != nil {
			// The link may have stopped working since the last try, e.g. used for
			// a reset, when an unconfirmed send had arrived.
			err := s.checkLink(ctx, *link)
			if errors.Is(err, ErrLinkInvalid) {
				return LinkResult{Outcome: OutcomeLinkInvalid}, nil
			}
			if err != nil {
				return LinkResult{}, err
			}
			outcome, err := s.mailLink(ctx, *link)
			return LinkResult{Outcome: outcome}, err
		}

		saved, err := s.saveLink(ctx, attemptID, userID)
		// The visitor got the same answer for each; the log and the job's
		// saved result say which it was.
		switch {
		case errors.Is(err, account.ErrUserNotFound) && userID == memberid.ID{}:
			return LinkResult{Outcome: OutcomeNoAccount}, nil
		case errors.Is(err, account.ErrUserNotFound):
			return LinkResult{Outcome: OutcomeNoRecipient}, nil
		case errors.Is(err, errUnverified):
			return LinkResult{Outcome: OutcomeUnverified}, nil
		}
		if limited, ok := errors.AsType[*attemptlimit.Error](err); ok {
			return LinkResult{Outcome: OutcomeOverLimits, Wait: limited.Wait}, nil
		}
		if err != nil {
			return LinkResult{}, err
		}
		link = &saved
		outcome, err := s.mailLink(ctx, saved)
		return LinkResult{Outcome: outcome}, err
	}
}

// saveLink saves a link for the request with attemptID to the account with
// userID, 0 for none, and counts it toward the account's limits, when the
// account exists, is active, has a verified email, and is under its limits.
// Otherwise it saves nothing. It returns storage's error unchanged, such as
// [account.ErrUserNotFound] for no active account, errUnverified for one
// with an unverified email, and an [*attemptlimit.Error] wrapping
// errOverLimits for one over its limits.
func (s *Service) saveLink(ctx context.Context, attemptID int64, userID memberid.ID) (savedLink, error) {
	secret, hash := randomsecret.New()

	var email string
	since := s.now().Add(-attemptRetention)
	err := s.storage.CreatePasswordResetLink(ctx, attemptID, userID, since, func(state LinkState) (Link, error) {
		// Under the account's lock, refuse unless the account may reset and is
		// under its limits.
		if !state.Verified {
			return Link{}, errUnverified
		}
		now := s.now()
		if wait := attemptlimit.Wait(state.LinksSent, now, linkBurstLimit, linkDailyLimit); wait > 0 {
			return Link{}, &attemptlimit.Error{Err: errOverLimits, Wait: wait}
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
