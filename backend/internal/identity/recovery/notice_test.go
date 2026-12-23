package recovery

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
