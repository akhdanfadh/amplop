package systememail

import (
	"context"
	"errors"
	"strings"
	"time"

	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

const (
	changeNoticePurpose = "system email change notice"
	changeNoticeSubject = "amplop's system email settings were changed"
)

// errChangeNoticeNotSent means a change notice's send failed in a way worth
// retrying. It carries only where the send failed, never the server's reply.
var errChangeNoticeNotSent = errors.New("system email change notice not sent")

// Replacement names the settings a save replaced: the ID of their copy, who
// saved, and when.
type Replacement struct {
	ID      int64
	ActorID memberid.ID
	SavedAt time.Time
}

// ChangeNoticeState is what one change notice needs from storage.
type ChangeNoticeState struct {
	Replaced       Record // the settings before the change, without what [Storage] sets on a save
	ActorEmail     string
	RecipientEmail string // empty when the recipient is missing or deactivated
}

// Administrators returns the IDs of the administrators a change is reported
// to: every active one, the one who saved included. It returns the storage's
// error.
func (s *Service) Administrators(ctx context.Context) ([]memberid.ID, error) {
	return s.storage.ListActiveAdministrators(ctx)
}

// SendChangeNotice emails the administrator with recipientID, at their current
// address, about the save that made replacement, and returns [OutcomeSent]. It
// sends nothing and returns [OutcomeNoRecipient] when they are missing or
// deactivated. A send that retrying cannot fix, a refused sign-in included,
// returns its outcome. It returns the storage's error, or an error wrapping
// errChangeNoticeNotSent for a send worth retrying, such as an unconfirmed
// one, after which the administrator may get the notice twice.
//
// DESIGN: the notice goes through the settings the change replaced, since the
// new ones may be a server of whoever got into an administrator's account. It
// asks for no passed test: one failing test message clears that mark, which
// would silence the notice.
func (s *Service) SendChangeNotice(ctx context.Context, replacement Replacement, recipientID memberid.ID) (Outcome, error) {
	state, err := s.storage.ReadSystemEmailChangeNotice(ctx, replacement.ID, replacement.ActorID, recipientID)
	if err != nil {
		return "", err
	}
	if state.RecipientEmail == "" {
		return OutcomeNoRecipient, nil
	}

	to, err := emailaddress.Parse(state.RecipientEmail)
	if err == nil {
		err = s.sendWith(ctx, state.Replaced, Outgoing{
			Purpose: changeNoticePurpose, To: to, Subject: changeNoticeSubject,
			Body: sensitive.NewText(s.changeNoticeBody(state.ActorEmail, replacement.SavedAt)),
		})
	}
	return SendOutcomeEndingAtRefusal(err, errChangeNoticeNotSent)
}

// DiscardReplacement deletes the replacement with replacementID once its
// notices have ended, so amplop keeps no password it has no use for. It
// returns the storage's error.
func (s *Service) DiscardReplacement(ctx context.Context, replacementID int64) error {
	return s.storage.DeleteSystemEmailReplacement(ctx, replacementID)
}

// FormatTime returns at as amplop's own emails write a time, in UTC. A job's
// saved input gives it in whatever zone it was read.
func FormatTime(at time.Time) string {
	return at.UTC().Format("2 January 2006 at 15:04 MST")
}

// changeNoticeBody returns the plain-text email about a save at savedAt from
// the account with actorEmail.
func (s *Service) changeNoticeBody(actorEmail string, savedAt time.Time) string {
	var b strings.Builder
	b.WriteString("On " + FormatTime(savedAt))
	b.WriteString(", the system email settings of amplop at ")
	b.WriteString(s.publicURL.String())
	b.WriteString(" were saved from the administrator account ")
	b.WriteString(actorEmail)
	b.WriteString(". They replaced the earlier settings, so amplop now sends its own emails, such as password reset links, through them.\n\n")
	b.WriteString("If you made this change or expected it, there is nothing to do.\n\n")
	b.WriteString("If you did not, someone else may be using that account, and may be receiving the password reset links amplop sends. " +
		"Contact the people who run your amplop server right away. In this order, they can:\n\n")
	b.WriteString("1. run host recovery for that account with the option --remove-system-email, which replaces its password, removes two-factor authentication if it has any, signs it out everywhere, and stops amplop from sending through the new settings,\n")
	b.WriteString("2. sign in to it, close registration, deactivate every member, and enter the earlier settings again, all in Settings,\n")
	b.WriteString("3. reactivate each member only while they speak to them, in person or by phone, and have them choose a new password at once.\n\n")
	b.WriteString("Until the earlier settings are back, don't use \"Forgot password?\": its link goes through the new settings, or nowhere.\n\n")
	b.WriteString("amplop sent this email through the earlier settings. It contains no password or code.\n")
	return b.String()
}
