package restorenotice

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
	emailPurpose       = "restore notice"
	emailSubject       = "amplop was restored from a backup"
	maintenanceSubject = "amplop needs an administrator: it was restored from a backup"

	// Nobody asked for this email, so it goes only through settings that have
	// shown they work.
	emailRequiresTested = true
)

// Outcome is how the email to one member ended without an error worth
// retrying. It names no address, so logs and workflow records may hold it.
type Outcome string

// OutcomeNotOwed means no email waits for the account, or it is deactivated or
// gone. Every other outcome is a [systememail.Outcome].
const OutcomeNotOwed Outcome = "skipped: no email waits for the account, or it is deactivated or gone"

// Failed reports whether o means that someone who should have had the email
// got none.
func (o Outcome) Failed() bool {
	return o != Outcome(systememail.OutcomeSent) && o != OutcomeNotOwed
}

// EmailEnd is how an email that waited ended, as it is saved.
type EmailEnd string

// How an email can end. An unsent one can be sent again
// ([Service.SendUnsent]).
const (
	EmailSent   EmailEnd = "sent"
	EmailUnsent EmailEnd = "unsent"
)

// errNotSent means the send failed in a way worth retrying. Its message names
// the failed step, never the server's reply.
var errNotSent = errors.New("restore notice not sent")

// Email is the email about a restore that waits for one account.
type Email struct {
	To              string
	Role            account.Role
	PasswordExpired bool       // no password signs in until a new one is set
	DataAsOf        *time.Time // the time the data is from; nil when not known
	// Whether the maintenance the restore started still lasts. Only an
	// administrator is emailed then.
	RestoreMaintenance bool
}

// SendEmail sends the email that waits for the user with userID, to their
// address now, and records that it went. It returns how the send ended, or an
// error for a failure worth retrying: storage's, or one wrapping errNotSent,
// after which the member may get the email twice. A caller that does not try
// again calls [Service.GiveUp].
func (s *Service) SendEmail(ctx context.Context, userID memberid.ID) (Outcome, error) {
	email, err := s.storage.ReadRestoreEmail(ctx, userID)
	if err != nil {
		return "", err
	}
	if email == nil {
		return OutcomeNotOwed, nil
	}

	subject, body := s.text(*email)
	_, err = s.mailer.Send(ctx, systememail.Outgoing{
		Purpose: emailPurpose, To: email.To, Subject: subject,
		Body:          sensitive.NewText(body),
		RequireTested: emailRequiresTested,
	})
	outcome, err := systememail.SendOutcome(err, errNotSent)
	if err != nil {
		return "", err
	}
	if outcome == systememail.OutcomeSent {
		// A failure here sends the email again with the next try. Accepted: a
		// database that answers the read above and refuses this write is rare,
		// and another copy costs less than none.
		if err := s.storage.EndRestoreEmail(ctx, userID, EmailSent); err != nil {
			return "", err
		}
	}
	return Outcome(outcome), nil
}

// GiveUp records that the email that waited for the user with userID did not
// go, so an administrator sees it and can have it sent again. It changes
// nothing when none waits, and returns storage's error.
func (s *Service) GiveUp(ctx context.Context, userID memberid.ID) error {
	return s.storage.EndRestoreEmail(ctx, userID, EmailUnsent)
}

// text returns the subject and the plain text of email.
func (s *Service) text(email Email) (subject, body string) {
	if email.RestoreMaintenance {
		return maintenanceSubject, s.maintenanceBody(email)
	}
	return emailSubject, s.body(email)
}

// opening returns the start of both emails: what happened, and from when the
// data is. whose names the mail in Gmail, e.g. "Your mail".
//
// DESIGN: the day alone. The data can be older than the backup, or newer than
// it when amplop ran on it before the restore was recorded, so nothing below
// asks the reader to compare a time: it asks what they see. The app shows the
// hour, in the reader's own zone.
func opening(email Email, whose string) string {
	from := ""
	if email.DataAsOf != nil {
		from = ", from around " + email.DataAsOf.UTC().Format("2 January 2006")
	}
	return "Your amplop was restored from a backup: it went back to an earlier copy of its data" + from + ". " +
		whose + " in Gmail is not affected.\n\n"
}

// guide names where an administrator who can't sign in reads what to do.
const guide = `"Administrator recovery" in amplop's self-hosting guide`

// maintenanceBody returns the plain text for an administrator until the
// maintenance the restore started has ended.
//
// DESIGN: it says how to get in, and that amplop waits for them; the app says
// the rest. It stays true for whoever reads it after maintenance has ended.
func (s *Service) maintenanceBody(email Email) string {
	before, after := "", `

If your password doesn't work, try the one you had before. Once maintenance has ended, set a new one with "Forgot password?" on the sign-in page. It is off until then.

If amplop asks for a code and yours doesn't work, use the authenticator app or backup codes you had before.

Still can't sign in? Follow `+guide+`, or ask the person who runs your amplop server to.
`
	if email.PasswordExpired {
		before = "The password you had before the restore no longer works. If you haven't set a new one since, follow " + guide +
			", or ask the person who runs your amplop server to.\n\n"
		after = "\n"
	}
	return opening(email, "Mail") +
		"Until maintenance ends, only administrators can sign in. " + before +
		`Open amplop the way you usually do, or here, and sign in:

` + s.publicURL.String() + `

amplop shows you what to check. Then press "End maintenance" to open amplop to everyone again. If the button is gone, someone has already done it.` + after
}

// body returns the plain text once that maintenance has ended.
//
// DESIGN: most readers find everything as they left it, so it first says how to
// get in and how to tell, and then what to do about each thing that is different.
// A member may read it in amplop, so after setting a new password: where the old
// one stopped, it says which one, and asks.
func (s *Service) body(email Email) string {
	how := `Everyone was signed out. Open amplop the way you usually do, or here, and sign in:

` + s.publicURL.String() + `

If you sign in as usual, with a code if you use one, and see the Gmail accounts you expect, you're done.

If something is different:

- Your password doesn't work: choose "Forgot password?" on the sign-in page and set a new one.
`
	if email.PasswordExpired {
		how = `Everyone was signed out, and the password you had before the restore no longer works. If you haven't set a new one since, open amplop the way you usually do, or here, and choose "Forgot password?" on the sign-in page:

` + s.publicURL.String() + `

amplop then emails you a link. Once you're signed in and see the Gmail accounts you expect, you're done.

If something is different:

`
	}
	administrator, help := "", "Ask your amplop administrator."
	if email.Role == account.RoleAdmin {
		administrator = "You're an administrator, so amplop also shows you what else to check.\n\n"
		help = "Follow " + guide + ", or ask the person who runs your amplop server to."
	}
	return opening(email, "Your mail") + how +
		`- amplop used to ask you for a code, and doesn't now: turn on two-factor authentication again in Security.
- amplop asks for a code, and yours doesn't work: use the authenticator app or backup codes you had before.
- A Gmail account is missing, or one you disconnected is back: connect or disconnect it again in Connected accounts.

` + administrator + "Can't sign in? " + help + "\n"
}
