package passwordreset

import (
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The notice's time comes from a saved job input, in whatever zone it was
// read, and the email says it in UTC.
func TestNoticeBodyUTC(t *testing.T) {
	// Given
	service := New(nil, nil, nil, nil, &url.URL{Scheme: "https", Host: "mail.example.com"}, nil)
	changedAt := time.Date(2026, time.October, 30, 1, 30, 0, 0, time.FixedZone("UTC+7", 7*60*60))

	// When
	body := service.noticeBody(changedAt)

	// Then
	assert.Contains(t, body, " was changed on 29 October 2026 at 18:30 UTC, ")
}
