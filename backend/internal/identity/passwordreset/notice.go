package passwordreset

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

const (
	noticePurpose = "password changed notice"
	noticeSubject = "Your amplop password was changed"
)

// errNoticeNotSent means a password changed notice's send failed in a way
// worth retrying. It carries only where the send failed, never the
// server's reply.
var errNoticeNotSent = errors.New("password changed notice not sent")

// NoticeState is what a password changed notice reads about its user.
type NoticeState struct {
	Email  string // the user's current email
	Active bool
}

// SendNotice emails the user with userID, at their current email, that their
// password changed at changedAt, and returns [OutcomeSent]. It sends nothing
// and returns [OutcomeNoRecipient] when the user is gone or deactivated. A send
// that retrying cannot fix returns its outcome, e.g.
// [OutcomeNotConfigured]. It returns storage's error, or an error wrapping
// errNoticeNotSent for a send worth retrying, such as an unconfirmed one,
// after which the user may get the notice twice. The notice job's step calls
// it, once per try.
func (s *Service) SendNotice(ctx context.Context, userID memberid.ID, changedAt time.Time) (Outcome, error) {
	// The job may run long after the reset, so it reads the address now.
	state, err := s.storage.ReadPasswordChangedNotice(ctx, userID)
	if errors.Is(err, account.ErrUserNotFound) {
		return OutcomeNoRecipient, nil
	}
	if err != nil {
		return "", err
	}
	if !state.Active {
		return OutcomeNoRecipient, nil
	}

	_, err = s.mail.Send(ctx, systememail.Outgoing{
		Purpose: noticePurpose, To: state.Email, Subject: noticeSubject, Body: sensitive.NewText(s.noticeBody(changedAt)),
	})
	outcome, err := systememail.SendOutcome(err, errNoticeNotSent)
	return Outcome(outcome), err
}

// noticeBody returns the plain-text email telling an account's owner that
// its password changed at changedAt, in UTC.
func (s *Service) noticeBody(changedAt time.Time) string {
	// The time comes from a saved job input, in whatever zone it was read.
	at := changedAt.UTC().Format("2 January 2006 at 15:04 MST")
	return "The password of your amplop account at " + s.publicURL.String() + " was changed on " +
		at + ", using a password reset link sent to this email address.\n\n" +
		"If you did this, you don't need to do anything.\n\n" +
		"If you didn't, someone else may be able to read your email. Contact your amplop administrator.\n"
}
