package systememail

import (
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The change notice says when the save happened, in UTC whatever zone the
// saved time was read in, on which server and from which account, and what to
// do in the order that works.
func TestChangeNoticeBody(t *testing.T) {
	// Given a save read back in another zone.
	service := New(nil, nil, nil, &url.URL{Scheme: "https", Host: "mail.example.com"}, nil, nil)
	savedAt := time.Date(2026, 12, 30, 21, 2, 0, 0, time.FixedZone("UTC+7", 7*60*60))

	// When
	body := service.changeNoticeBody("admin@example.com", savedAt)

	// Then
	assert.Equal(t, "On 30 December 2026 at 14:02 UTC, the system email settings of amplop at https://mail.example.com were saved from the administrator account admin@example.com. "+
		"They replaced the earlier settings, so amplop now sends its own emails, such as password reset links, through them.\n\n"+
		"If you made this change or expected it, there is nothing to do.\n\n"+
		"If you did not, someone else may be using that account, and may be receiving the password reset links amplop sends. Contact the people who run your amplop server right away. In this order, they can:\n\n"+
		"1. run host recovery for that account with the option --remove-system-email, which replaces its password, removes two-factor authentication if it has any, signs it out everywhere, and stops amplop from sending through the new settings,\n"+
		"2. sign in to it, close registration, deactivate every member, and enter the earlier settings again, all in Settings,\n"+
		"3. reactivate each member only while they speak to them, in person or by phone, and have them choose a new password at once.\n\n"+
		"Until the earlier settings are back, don't use \"Forgot password?\": its link goes through the new settings, or nowhere.\n\n"+
		"amplop sent this email through the earlier settings. It contains no password or code.\n", body)
}
