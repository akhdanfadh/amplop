// Package restorenotice tells each member that amplop's database was restored
// from a backup, by email and by a notice in the app.
package restorenotice

import (
	"context"
	"errors"
	"net/url"
	"time"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/memberid"
)

// Notice is the restore a member is told of in the app.
type Notice struct {
	RestoredAt time.Time  // when the restore was recorded
	DataAsOf   *time.Time // the time the data is from; nil when not known
	// When the member dismissed the banner; nil when they have not.
	DismissedAt *time.Time
}

// Service shows and dismisses the notice in the app, and sends the email.
//
// DESIGN: both, because each reaches someone the other can't. The email
// reaches whoever can't sign in to see the notice, e.g. since their password
// stopped. The notice reaches everyone where system email is not set
// up or can't send. Dismissing the banner does not stop the email: it ends what
// the app shows, nothing else.
type Service struct {
	storage   Storage
	mailer    *systememail.Service
	publicURL *url.URL
	now       func() time.Time
}

// New returns a [Service] on storage that sends with mailer, links to
// publicURL, and takes the time from now.
func New(storage Storage, mailer *systememail.Service, publicURL *url.URL, now func() time.Time) *Service {
	return &Service{storage: storage, mailer: mailer, publicURL: publicURL, now: now}
}

// Current returns the notice of the user with userID, dismissed or not, nil
// for none, or storage's error.
func (s *Service) Current(ctx context.Context, userID memberid.ID) (*Notice, error) {
	return s.storage.ReadRestoreNotice(ctx, userID)
}

// Action is what an administrator can ask of the emails about a restore.
type Action string

// ActionSend is [Service.SendUnsent].
const ActionSend Action = "send"

// Actions returns every [Action].
func Actions() []Action { return []Action{ActionSend} }

// emailsEndAfter is how long after a restore amplop still lists and emails
// those it missed: later, the news helps nobody, and an address refused for
// good, or an amplop that never sets up system email, would keep the list for
// ever. amplop's own choice. The end of maintenance emails whenever it comes;
// whoever it then misses is not listed after this time.
const emailsEndAfter = 30 * 24 * time.Hour

// Emails are the active accounts whose email about the last restore is not
// sent, by address.
type Emails struct {
	RestoredAt     time.Time // when the restore was recorded; zero for none
	Waiting        []string  // on its way
	Unsent         []string  // none is on its way, and [Service.SendUnsent] would send one
	AllowedActions []Action  // what [Service.SendUnsent] accepts now
}

// Emails returns whose email about the last restore is not sent, nobody once
// that restore is too long ago, or storage's error.
func (s *Service) Emails(ctx context.Context) (Emails, error) {
	emails, err := s.storage.ListRestoreEmails(ctx)
	if err != nil {
		return Emails{}, err
	}
	if s.ended(emails) {
		return Emails{RestoredAt: emails.RestoredAt}, nil
	}
	err = s.checkSend(ctx)
	switch {
	case err == nil:
		emails.AllowedActions = Actions()
	case !errors.Is(err, systememail.ErrNotConfigured) && !errors.Is(err, systememail.ErrNotTested):
		return Emails{}, err
	}
	return emails, nil
}

// ended reports whether the restore emails tells of is too long ago to email
// anyone about, or there was none.
func (s *Service) ended(emails Emails) bool {
	return s.now().Sub(emails.RestoredAt) > emailsEndAfter
}

// checkSend returns nil when system email can send the emails, or the errors
// [Service.SendUnsent] names.
func (s *Service) checkSend(ctx context.Context) error {
	saved, err := s.storage.ReadSystemEmail(ctx)
	if err != nil {
		return err
	}
	return CheckSettings(saved)
}

// CheckSettings returns nil when the emails about a restore can go through
// saved, or the errors [Service.SendUnsent] names.
func CheckSettings(saved *systememail.Record) error {
	_, err := systememail.CheckSettings(saved, emailRequiresTested)
	return err
}

// SendUnsent has the email about the last restore sent to each account of
// [Emails.Unsent], in the background. It returns
// [systememail.ErrNotConfigured] or [systememail.ErrNotTested] while system
// email can't send them, or storage's error.
func (s *Service) SendUnsent(ctx context.Context) error {
	// The storage asks too, and saves nothing. Asked here, so the administrator
	// learns that nothing would go.
	if err := s.checkSend(ctx); err != nil {
		return err
	}
	emails, err := s.storage.ListRestoreEmails(ctx)
	if err != nil || s.ended(emails) {
		return err
	}
	return s.storage.EnqueueRestoreEmails(ctx)
}

// Dismiss ends the banner of the user with userID, in every browser. It
// returns storage's error.
func (s *Service) Dismiss(ctx context.Context, userID memberid.ID) error {
	return s.storage.DismissRestoreNotice(ctx, userID, s.now())
}
