package recovery

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// NoticeOutcome is how a recovery notice ended without an error worth
// retrying. It names no address, so logs and workflow records may hold it.
type NoticeOutcome string

// How a recovery notice can end: sent, skipped, or failed for good.
const (
	NoticeSent          NoticeOutcome = "sent"
	NoticeNoRecipient   NoticeOutcome = "skipped: the account is missing or deactivated"
	NoticeNotConfigured NoticeOutcome = "skipped: system email is not configured"
	NoticeNotTested     NoticeOutcome = "skipped: system email has not passed a test"
	NoticeUnsendable    NoticeOutcome = "failed: the address or the saved password is unusable"
	NoticeRefused       NoticeOutcome = "failed: the mail server refused the address for good"
)

// ErrNoticeNotSent means a recovery notice's send failed in a way worth
// retrying. Its message names the failed step and whether the send is
// unconfirmed, never the server's reply.
var ErrNoticeNotSent = errors.New("recovery notice not sent")

// NoticeState is what one recovery notice needs from storage: its
// recipient now, and the recovered account's email.
type NoticeState struct {
	RecipientEmail  string
	RecipientActive bool   // deactivated_at is not set
	RecoveredEmail  string // empty when that account no longer exists
}

// recoveryNoticeStorage reads what a recovery notice needs.
type recoveryNoticeStorage interface {
	// ReadRecoveryNotice returns the [NoticeState] of the notice to the
	// user with recipientID about the one with recoveredID, who may be the
	// same. A missing recipient returns [account.ErrUserNotFound].
	ReadRecoveryNotice(ctx context.Context, recoveredID, recipientID memberid.ID) (NoticeState, error)

	// ListActiveAdministrators returns the IDs of the administrators that
	// are not deactivated, oldest first.
	ListActiveAdministrators(ctx context.Context) ([]memberid.ID, error)
}

type noticeSender interface {
	Send(ctx context.Context, outgoing systememail.Outgoing) (int64, error)
}

// Service tells every administrator that host recovery replaced an
// administrator's password, so someone else running it does not go
// unnoticed: the recovered one gets a notice, the others an alert.
type Service struct {
	storage   recoveryNoticeStorage
	mailer    noticeSender
	publicURL *url.URL
}

// New returns [Service] given storage, the [systememail.Service]
// that sends, and the public URL links start with.
func New(storage recoveryNoticeStorage, mailer noticeSender, publicURL *url.URL) *Service {
	return &Service{storage: storage, mailer: mailer, publicURL: publicURL}
}

// Administrators returns the IDs of the administrators a recovery is
// reported to: every active one, the recovered one included. It returns
// storage's error.
func (n *Service) Administrators(ctx context.Context) ([]memberid.ID, error) {
	return n.storage.ListActiveAdministrators(ctx)
}

// Send tells the administrator with recipientID about the recovery of the
// one with recoveredID at recoveredAt, at the recipient's current address,
// with the system email settings: their own notice when the two are the
// same, an alert otherwise. It returns [NoticeSent], or the outcome that ends it unsent:
// the recipient now missing or deactivated, settings missing or untested,
// an address or saved password that cannot work, or a recipient the mail
// server refused with a 5xx reply. It returns an error,
// with no outcome, only for a failure worth retrying: storage's,
// [ErrNoticeNotSent] for a failed send, an unconfirmed one included, or
// ctx's error.
func (n *Service) Send(ctx context.Context, recoveredID memberid.ID, recoveredAt time.Time, recipientID memberid.ID) (NoticeOutcome, error) {
	// 1. Read the recipient now, not when the list was made: a retry or a
	// resumed run can come long after, and workers check that an account
	// is active before acting for it.
	state, err := n.storage.ReadRecoveryNotice(ctx, recoveredID, recipientID)
	if errors.Is(err, account.ErrUserNotFound) {
		return NoticeNoRecipient, nil
	}
	if err != nil {
		return "", err
	}
	if !state.RecipientActive {
		return NoticeNoRecipient, nil
	}

	// 2. Write the recovered administrator's notice, or another's alert.
	outgoing := systememail.Outgoing{
		To: state.RecipientEmail,
		// Untested settings have not shown they work; a failing send would
		// only be retried until it gives up.
		RequireTested: true,
	}
	if recoveredID == recipientID {
		outgoing.Purpose = "recovery notice"
		outgoing.Subject = "Your amplop administrator account was recovered"
		outgoing.Body = sensitive.NewText(n.ownBody(state.RecoveredEmail, recoveredAt))
	} else {
		outgoing.Purpose = "recovery alert"
		outgoing.Subject = "An amplop administrator account was recovered"
		outgoing.Body = sensitive.NewText(n.alertBody(state.RecoveredEmail, recoveredAt))
	}

	// 3. Send it, and turn a failure retrying cannot fix into an outcome.
	_, err = n.mailer.Send(ctx, outgoing)
	switch {
	case err == nil:
		return NoticeSent, nil
	case errors.Is(err, systememail.ErrNotConfigured):
		return NoticeNotConfigured, nil
	case errors.Is(err, systememail.ErrNotTested):
		return NoticeNotTested, nil
	case errors.Is(err, systememail.ErrPasswordUnreadable), errors.Is(err, emailaddress.ErrInvalid):
		return NoticeUnsendable, nil
	}

	failed, isSendError := errors.AsType[*systememail.SendError](err)
	// A recipient refused with a 5xx reply would only be refused again and
	// hold up the next administrators. Other 5xx refusals are about amplop's
	// settings, which an administrator can fix while the send retries.
	if isSendError && failed.Reason == systememail.ReasonRecipient && failed.Permanent {
		return NoticeRefused, nil
	}

	// 4. Return any other failure, to be retried: it may pass, an
	// unconfirmed send included, and a second copy of this notice costs
	// less than none.
	if isSendError {
		// The server's reply can quote what amplop sent it, the SMTP password
		// included, and DBOS keeps this error with the run; system email has
		// logged the reply already.
		state := ""
		if failed.Unconfirmed {
			state = ", unconfirmed"
		}
		return "", fmt.Errorf("%w: failed at %s%s", ErrNoticeNotSent, failed.Reason, state)
	}
	return "", err
}

// on returns the start of a sentence saying when at was, in UTC.
func on(at time.Time) string {
	return "On " + at.UTC().Format("2 January 2006 at 15:04 MST")
}

// ownBody returns the plain-text notice to the recovered administrator,
// whose address is email, recovered at recoveredAt.
func (n *Service) ownBody(email string, recoveredAt time.Time) string {
	signIn := *n.publicURL
	signIn.Path = "/sign-in"
	security := *n.publicURL
	security.Path = "/security"

	var b strings.Builder
	b.WriteString(on(recoveredAt))
	b.WriteString(", someone with access to the server that runs amplop at ")
	b.WriteString(n.publicURL.String())
	b.WriteString(" used host recovery on your administrator account, ")
	b.WriteString(email)
	b.WriteString(". It:\n\n")
	b.WriteString("- replaced your password with one they chose,\n")
	b.WriteString("- disconnected your authenticator app and deleted your backup codes,\n")
	b.WriteString("- signed you out everywhere.\n\n")
	b.WriteString("If you asked for this, sign in with the new password:\n\n")
	b.WriteString(signIn.String())
	b.WriteString("\n\n")
	b.WriteString("Then set up two-factor authentication again: amplop asks for it as soon as you sign in, and until you do, your account can do nothing else. It opens here too:\n\n")
	b.WriteString(security.String())
	b.WriteString("\n\n")
	b.WriteString("If you did not ask for this, someone else may now control your administrator account. " +
		"Contact the people who run your amplop server right away: they can run host recovery again to help you get your account back.\n\n")
	b.WriteString("This email contains no password or code.\n")
	return b.String()
}

// alertBody returns the plain-text alert to another administrator about
// the recovery at recoveredAt of the account with email, empty when that
// account no longer exists.
func (n *Service) alertBody(email string, recoveredAt time.Time) string {
	recovered := "an administrator account"
	if email != "" {
		recovered = "the administrator account " + email
	}

	var b strings.Builder
	b.WriteString(on(recoveredAt))
	b.WriteString(", someone with access to the server that runs amplop at ")
	b.WriteString(n.publicURL.String())
	b.WriteString(" used host recovery on ")
	b.WriteString(recovered)
	b.WriteString(". It replaced that account's password with one they chose, ")
	b.WriteString("disconnected its authenticator app, deleted its backup codes, and signed it out everywhere.\n\n")
	b.WriteString("You are getting this because you are also an administrator. If you expected this, there is nothing to do.\n\n")
	b.WriteString("If you did not expect this, someone else may now control that account. " +
		"Check with its owner, and contact the people who run your amplop server right away.\n\n")
	b.WriteString("This email contains no password or code.\n")
	return b.String()
}
