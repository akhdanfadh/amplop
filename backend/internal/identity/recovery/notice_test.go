package recovery

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/emailaddress"
)

var noticeRecoveredAt = time.Date(2026, 11, 3, 11, 16, 0, 0, time.UTC)

// A recipient that cannot be read is no outcome but an error to retry;
// a missing or deactivated one is held by the server tests.
func TestCheckRecipient(t *testing.T) {
	lost := errors.New("connection lost")

	outcome, err := checkRecipient(NoticeState{}, lost)

	require.ErrorIs(t, err, lost)
	assert.Empty(t, outcome)
}

// Each way system email's send can end has its outcome; only failures a
// retry may fix return an error, and that error never quotes the server's
// reply, which DBOS keeps with the run.
func TestSendOutcome(t *testing.T) {
	lost := errors.New("connection lost")
	reply := errors.New("535 authentication failed for password hunter2")
	cases := map[string]struct {
		err      error
		want     NoticeOutcome
		retry    error
		retryMsg string
	}{
		"sent":                       {want: NoticeSent},
		"not configured":             {err: systememail.ErrNotConfigured, want: NoticeNotConfigured},
		"not tested":                 {err: systememail.ErrNotTested, want: NoticeNotTested},
		"password unreadable":        {err: systememail.ErrPasswordUnreadable, want: NoticeUnsendable},
		"invalid address":            {err: emailaddress.ErrInvalid, want: NoticeUnsendable},
		"recipient refused for good": {err: &systememail.SendError{Reason: systememail.ReasonRecipient, Err: lost, Permanent: true}, want: NoticeRefused},
		"recipient refused for now": {
			err: &systememail.SendError{Reason: systememail.ReasonRecipient, Err: lost}, retry: ErrNoticeNotSent,
			retryMsg: "recovery notice not sent: failed at recipient",
		},
		"sign-in refused for good": {
			err: &systememail.SendError{Reason: systememail.ReasonAuth, Err: reply, Permanent: true}, retry: ErrNoticeNotSent,
			retryMsg: "recovery notice not sent: failed at auth",
		},
		"unconfirmed": {
			err: &systememail.SendError{Reason: systememail.ReasonTimeout, Err: reply, Unconfirmed: true}, retry: ErrNoticeNotSent,
			retryMsg: "recovery notice not sent: failed at timeout, unconfirmed",
		},
		"settings unreadable": {err: lost, retry: lost, retryMsg: lost.Error()},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			outcome, err := sendOutcome(c.err)

			assert.Equal(t, c.want, outcome)
			require.ErrorIs(t, err, c.retry)
			if c.retry != nil {
				assert.EqualError(t, err, c.retryMsg)
			}
		})
	}
}

// Each body says when, on which server and to which account recovery
// happened, what it changed, and what to do; an alert about an account
// that is gone names no address.
func TestRecoveryNoticeBodies(t *testing.T) {
	notices := New(nil, nil, &url.URL{Scheme: "https", Host: "mail.example.com"})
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
