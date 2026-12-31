package restorenotice

import (
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/identity/account"
)

// Each text whole, by who reads it, whether their password stopped, and whether
// the restore's maintenance still lasts.
func TestEmailTexts(t *testing.T) {
	const (
		// With the day the data is from, in UTC.
		opened = "Your amplop was restored from a backup: it went back to an earlier copy of its data, from around 28 December 2026"

		memberStopped = `. Your mail in Gmail is not affected.

Everyone was signed out, and the password you had before the restore no longer works. If you haven't set a new one since, open amplop the way you usually do, or here, and choose "Forgot password?" on the sign-in page:

https://mail.example.com

amplop then emails you a link. Once you're signed in and see the Gmail accounts you expect, you're done.

If something is different:

- amplop used to ask you for a code, and doesn't now: turn on two-factor authentication again in Security.
- amplop asks for a code, and yours doesn't work: use the authenticator app or backup codes you had before.
- A Gmail account is missing, or one you disconnected is back: connect or disconnect it again in Connected accounts.

`
		memberKept = `. Your mail in Gmail is not affected.

Everyone was signed out. Open amplop the way you usually do, or here, and sign in:

https://mail.example.com

If you sign in as usual, with a code if you use one, and see the Gmail accounts you expect, you're done.

If something is different:

- Your password doesn't work: choose "Forgot password?" on the sign-in page and set a new one.
- amplop used to ask you for a code, and doesn't now: turn on two-factor authentication again in Security.
- amplop asks for a code, and yours doesn't work: use the authenticator app or backup codes you had before.
- A Gmail account is missing, or one you disconnected is back: connect or disconnect it again in Connected accounts.

`
		memberHelp = "Can't sign in? Ask your amplop administrator.\n"
		adminHelp  = `You're an administrator, so amplop also shows you what else to check.

Can't sign in? Follow "Administrator recovery" in amplop's self-hosting guide, or ask the person who runs your amplop server to.
`
		maintenanceStopped = `. Mail in Gmail is not affected.

Until maintenance ends, only administrators can sign in. The password you had before the restore no longer works. If you haven't set a new one since, follow "Administrator recovery" in amplop's self-hosting guide, or ask the person who runs your amplop server to.

Open amplop the way you usually do, or here, and sign in:

https://mail.example.com

amplop shows you what to check. Then press "End maintenance" to open amplop to everyone again. If the button is gone, someone has already done it.
`
		maintenanceWorks = `. Mail in Gmail is not affected.

Until maintenance ends, only administrators can sign in. Open amplop the way you usually do, or here, and sign in:

https://mail.example.com

amplop shows you what to check. Then press "End maintenance" to open amplop to everyone again. If the button is gone, someone has already done it.

If your password doesn't work, try the one you had before. Once maintenance has ended, set a new one with "Forgot password?" on the sign-in page. It is off until then.

If amplop asks for a code and yours doesn't work, use the authenticator app or backup codes you had before.

Still can't sign in? Follow "Administrator recovery" in amplop's self-hosting guide, or ask the person who runs your amplop server to.
`
	)
	// Given a time that is a day later in its own zone than in UTC.
	dataAsOf := time.Date(2026, time.December, 29, 6, 58, 0, 0, time.FixedZone("UTC+7", 7*60*60))
	service := New(nil, nil, &url.URL{Scheme: "https", Host: "mail.example.com"}, nil)

	for _, c := range []struct {
		name          string
		email         Email
		subject, body string
	}{
		{"a member whose password stopped", Email{Role: account.RoleMember, PasswordExpired: true, DataAsOf: &dataAsOf},
			emailSubject, opened + memberStopped + memberHelp},
		{"a member whose password works", Email{Role: account.RoleMember, DataAsOf: &dataAsOf},
			emailSubject, opened + memberKept + memberHelp},
		{"an administrator after maintenance, password stopped", Email{Role: account.RoleAdmin, PasswordExpired: true, DataAsOf: &dataAsOf},
			emailSubject, opened + memberStopped + adminHelp},
		{"an administrator after maintenance, password works", Email{Role: account.RoleAdmin, DataAsOf: &dataAsOf},
			emailSubject, opened + memberKept + adminHelp},
		{"an administrator during maintenance, password stopped", Email{Role: account.RoleAdmin, PasswordExpired: true, DataAsOf: &dataAsOf, RestoreMaintenance: true},
			maintenanceSubject, opened + maintenanceStopped},
		{"an administrator during maintenance, password works", Email{Role: account.RoleAdmin, DataAsOf: &dataAsOf, RestoreMaintenance: true},
			maintenanceSubject, opened + maintenanceWorks},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When
			subject, body := service.text(c.email)

			// Then
			assert.Equal(t, c.subject, subject)
			assert.Equal(t, c.body, body)
		})
	}
}
