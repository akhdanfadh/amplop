package recovery

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
)

var noticeRecoveredAt = time.Date(2026, 11, 3, 11, 16, 0, 0, time.UTC)

// IDs of the accounts in these tests: [recoveredID] was recovered,
// otherAdminID is another administrator.
var (
	recoveredID  = memberid.From(7)
	otherAdminID = memberid.From(8)
)

// noticeUser is an account in [noticeMemory].
type noticeUser struct {
	email  string
	active bool
}

// noticeMemory answers a recovery notice's reads from users by ID and the
// active administrators, or with readErr.
type noticeMemory struct {
	users   map[memberid.ID]noticeUser
	admins  []memberid.ID
	readErr error
}

func (m *noticeMemory) ReadRecoveryNotice(_ context.Context, recoveredID, recipientID memberid.ID) (NoticeState, error) {
	if m.readErr != nil {
		return NoticeState{}, m.readErr
	}
	recipient, ok := m.users[recipientID]
	if !ok {
		return NoticeState{}, account.ErrUserNotFound
	}
	return NoticeState{
		RecipientEmail:  recipient.email,
		RecipientActive: recipient.active,
		RecoveredEmail:  m.users[recoveredID].email,
	}, nil
}

func (m *noticeMemory) ListActiveAdministrators(context.Context) ([]memberid.ID, error) {
	return m.admins, m.readErr
}

// noticeMailer records what it is asked to send and answers with err.
type noticeMailer struct {
	sent []systememail.Outgoing
	err  error
}

func (m *noticeMailer) Send(_ context.Context, outgoing systememail.Outgoing) (int64, error) {
	m.sent = append(m.sent, outgoing)
	return 1, m.err
}

// twoAdmins returns storage with the recovered administrator and another,
// both active.
func twoAdmins() *noticeMemory {
	return &noticeMemory{
		users: map[memberid.ID]noticeUser{
			recoveredID:  {email: "admin@example.com", active: true},
			otherAdminID: {email: "other@example.com", active: true},
		},
		admins: []memberid.ID{recoveredID, otherAdminID},
	}
}

func testNotices(storage *noticeMemory, mailer *noticeMailer) *Service {
	return New(storage, mailer, &url.URL{Scheme: "https", Host: "mail.example.com"})
}

// The notice goes to every active administrator storage lists.
func TestRecoveryNoticeAdministrators(t *testing.T) {
	admins, err := testNotices(twoAdmins(), &noticeMailer{}).Administrators(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []memberid.ID{recoveredID, otherAdminID}, admins)
}

// A failed list is returned, to be retried.
func TestRecoveryNoticeAdministratorsError(t *testing.T) {
	lost := errors.New("connection lost")

	_, err := testNotices(&noticeMemory{readErr: lost}, &noticeMailer{}).Administrators(t.Context())

	require.ErrorIs(t, err, lost)
}

// Each way a send can end has its outcome; only failures worth retrying
// are errors, unconfirmed sends included.
func TestRecoveryNoticeSend(t *testing.T) {
	lost := errors.New("connection lost")
	cases := map[string]struct {
		sendErr error
		want    NoticeOutcome
		retry   error
	}{
		"sent":                      {want: NoticeSent},
		"not configured":            {sendErr: systememail.ErrNotConfigured, want: NoticeNotConfigured},
		"not tested":                {sendErr: systememail.ErrNotTested, want: NoticeNotTested},
		"password unreadable":       {sendErr: systememail.ErrPasswordUnreadable, want: NoticeUnsendable},
		"invalid address":           {sendErr: emailaddress.ErrInvalid, want: NoticeUnsendable},
		"settings unreadable":       {sendErr: lost, retry: lost},
		"server failed":             {sendErr: &systememail.SendError{Reason: systememail.ReasonConnect, Err: lost}, retry: ErrNoticeNotSent},
		"unconfirmed":               {sendErr: &systememail.SendError{Reason: systememail.ReasonTimeout, Err: lost, Unconfirmed: true}, retry: ErrNoticeNotSent},
		"recipient refused":         {sendErr: &systememail.SendError{Reason: systememail.ReasonRecipient, Err: lost, Permanent: true}, want: NoticeRefused},
		"recipient refused for now": {sendErr: &systememail.SendError{Reason: systememail.ReasonRecipient, Err: lost}, retry: ErrNoticeNotSent},
		"sign-in refused":           {sendErr: &systememail.SendError{Reason: systememail.ReasonAuth, Err: lost, Permanent: true}, retry: ErrNoticeNotSent},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			mailer := &noticeMailer{err: c.sendErr}

			outcome, err := testNotices(twoAdmins(), mailer).Send(t.Context(), recoveredID, noticeRecoveredAt, recoveredID)

			if c.retry != nil {
				require.ErrorIs(t, err, c.retry)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, c.want, outcome)
			require.Len(t, mailer.sent, 1)
			assert.True(t, mailer.sent[0].RequireTested, "untested settings send nothing")
		})
	}
}

// A failed send's error names the step and whether it is unconfirmed, never
// the server's reply, which can quote what amplop sent it, e.g. the SMTP
// password; DBOS keeps the error with the run.
func TestRecoveryNoticeSendErrorText(t *testing.T) {
	reply := errors.New("535 authentication failed for password hunter2")
	mailer := &noticeMailer{err: &systememail.SendError{Reason: systememail.ReasonAuth, Err: reply, Unconfirmed: true}}

	_, err := testNotices(twoAdmins(), mailer).Send(t.Context(), recoveredID, noticeRecoveredAt, otherAdminID)

	require.ErrorIs(t, err, ErrNoticeNotSent)
	assert.NotContains(t, err.Error(), "hunter2")
	assert.Contains(t, err.Error(), "auth")
	assert.Contains(t, err.Error(), "unconfirmed")
}

// Each send reads the recipient again, since a retry or a resumed run can
// come long after the list: a deactivated or missing administrator gets
// nothing, and a changed address gets the notice.
func TestRecoveryNoticeSendRechecks(t *testing.T) {
	cases := map[string]struct {
		recipient *noticeUser // nil: missing
		want      NoticeOutcome
		to        []string
	}{
		"address changed": {recipient: &noticeUser{email: "moved@example.com", active: true}, want: NoticeSent, to: []string{"moved@example.com"}},
		"deactivated":     {recipient: &noticeUser{email: "other@example.com"}, want: NoticeNoRecipient},
		"missing":         {want: NoticeNoRecipient},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			storage := twoAdmins()
			delete(storage.users, otherAdminID)
			if c.recipient != nil {
				storage.users[otherAdminID] = *c.recipient
			}
			mailer := &noticeMailer{}

			outcome, err := testNotices(storage, mailer).Send(t.Context(), recoveredID, noticeRecoveredAt, otherAdminID)
			require.NoError(t, err)

			assert.Equal(t, c.want, outcome)
			var to []string
			for _, sent := range mailer.sent {
				to = append(to, sent.To)
			}
			assert.Equal(t, c.to, to)
		})
	}
}

// The recovered administrator learns what changed, how to finish if it was
// expected, and what to do if not. It holds no secret, so logs may quote
// the server's reply.
func TestRecoveryNoticeOwnMessage(t *testing.T) {
	mailer := &noticeMailer{}

	_, err := testNotices(twoAdmins(), mailer).Send(t.Context(), recoveredID, noticeRecoveredAt, recoveredID)
	require.NoError(t, err)

	require.Len(t, mailer.sent, 1)
	sent := mailer.sent[0]
	assert.Equal(t, "admin@example.com", sent.To)
	assert.Equal(t, "recovery notice", sent.Purpose)
	assert.False(t, sent.Private)
	assert.Equal(t, "Your amplop administrator account was recovered", sent.Subject)
	for _, want := range []string{
		"3 November 2026 at 11:16 UTC", "admin@example.com", "replaced your password",
		"https://mail.example.com/sign-in", "https://mail.example.com/security",
		"If you did not ask for this",
	} {
		assert.Contains(t, sent.Body.Reveal(), want)
	}
}

// Another administrator learns which account was recovered and when, and
// what to do if it was unexpected.
func TestRecoveryNoticeAlertMessage(t *testing.T) {
	mailer := &noticeMailer{}

	_, err := testNotices(twoAdmins(), mailer).Send(t.Context(), recoveredID, noticeRecoveredAt, otherAdminID)
	require.NoError(t, err)

	require.Len(t, mailer.sent, 1)
	sent := mailer.sent[0]
	assert.Equal(t, "other@example.com", sent.To)
	assert.Equal(t, "recovery alert", sent.Purpose)
	assert.Equal(t, "An amplop administrator account was recovered", sent.Subject)
	for _, want := range []string{
		"3 November 2026 at 11:16 UTC", "admin@example.com", "you are also an administrator",
		"If you did not expect this",
	} {
		assert.Contains(t, sent.Body.Reveal(), want)
	}
	assert.NotContains(t, sent.Body.Reveal(), "/security", "the steps to finish are the recovered administrator's")
}

// An alert still goes out when the recovered account no longer exists,
// naming no address.
func TestRecoveryNoticeAlertRecoveredGone(t *testing.T) {
	storage := twoAdmins()
	delete(storage.users, recoveredID)
	mailer := &noticeMailer{}

	outcome, err := testNotices(storage, mailer).Send(t.Context(), recoveredID, noticeRecoveredAt, otherAdminID)
	require.NoError(t, err)

	assert.Equal(t, NoticeSent, outcome)
	require.Len(t, mailer.sent, 1)
	assert.Contains(t, mailer.sent[0].Body.Reveal(), "used host recovery on an administrator account.")
}

// Each body says when, on which server and to which account recovery
// happened, what it changed, and what to do; an alert about an account
// that is gone names no address.
func TestRecoveryNoticeBodies(t *testing.T) {
	notices := testNotices(twoAdmins(), &noticeMailer{})
	const (
		own = "On 3 November 2026 at 11:16 UTC, someone with access to the server that runs amplop at https://mail.example.com used host recovery on your administrator account, admin@example.com. It:\n\n" +
			"- replaced your password with one they chose,\n" +
			"- disconnected your authenticator app and deleted your backup codes,\n" +
			"- signed you out everywhere.\n\n" +
			"If you asked for this, sign in with the new password:\n\n" +
			"https://mail.example.com/sign-in\n\n" +
			"Then set up two-factor authentication again: amplop asks for it as soon as you sign in, and until you do, your account can do nothing else. It opens here too:\n\n" +
			"https://mail.example.com/security\n\n" +
			"If you did not ask for this, someone else may now control your administrator account. Contact the people who run your amplop server right away: they can run host recovery again to help you get your account back.\n\n" +
			"This email contains no password or code.\n"
		alertRest = ". It replaced that account's password with one they chose, disconnected its authenticator app, deleted its backup codes, and signed it out everywhere.\n\n" +
			"You are getting this because you are also an administrator. If you expected this, there is nothing to do.\n\n" +
			"If you did not expect this, someone else may now control that account. Check with its owner, and contact the people who run your amplop server right away.\n\n" +
			"This email contains no password or code.\n"
		alertStart = "On 3 November 2026 at 11:16 UTC, someone with access to the server that runs amplop at https://mail.example.com used host recovery on "
	)
	// A time in another zone is stated in UTC.
	at := noticeRecoveredAt.In(time.FixedZone("UTC+7", 7*60*60))

	assert.Equal(t, own, notices.ownBody("admin@example.com", at))
	assert.Equal(t, alertStart+"the administrator account admin@example.com"+alertRest, notices.alertBody("admin@example.com", at))
	assert.Equal(t, alertStart+"an administrator account"+alertRest, notices.alertBody("", at))
}
