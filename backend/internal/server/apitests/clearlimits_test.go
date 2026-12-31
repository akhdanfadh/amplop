package apitests

import (
	"fmt"
	"net/http"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// clearLimitsOutput is what clear-limits prints for how many attempts each
// limit had counted: sign-in, two-factor codes, registration, password reset
// requests, password reset links, verification links, sending, and test
// messages of system email.
func clearLimitsOutput(counted [8]int) string {
	return fmt.Sprintf(`Cleared what these limits had counted:
  Wrong passwords and setup tokens      %d
  Wrong authenticator and backup codes  %d
  Registration emails                   %d
  Password reset requests               %d
  Password reset links                  %d
  Email verification links              %d
  Messages sent                         %d
  Test messages of system email         %d
Not cleared: unfinished Gmail connections, syncing by hand, running searches,
and bursts of requests. They clear themselves within minutes.
`, counted[0], counted[1], counted[2], counted[3], counted[4], counted[5], counted[6], counted[7])
}

// clear-limits lets everyone a limit refuses try again at once, beside a
// running server, and says how many attempts each limit had counted. It ends
// nothing else: members stay signed in, and links already sent stay.
func TestClearLimits(t *testing.T) {
	t.Parallel()

	// Given a member with two-factor on and a Gmail account, who asked for a
	// verification link, on a deployment with registration open.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
	openRegistration(t, api, deployment.Admin(t))
	member := deployment.Member(t)
	id := memberID(t, deployment, servertest.MemberEmail)
	account := connectGmail(t, deployment, api, member)
	secret, _ := enrollTOTP(t, deployment, api, member, servertest.MemberPassword)
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE id = $1", id)
	require.NoError(t, err)
	requestLink(t, api, member)
	deployment.ClearLimits(t)

	// Given every limit that keeps attempts is full.
	now := deployment.Clock.Now()
	saveSignInFailures(t, deployment, servertest.MemberEmail, visitorClient, pairFailures, now)
	saveCodeFailures(t, deployment, id, dailyCodeFailures, now)
	saveRegistrationAttempts(t, deployment, 50, "other@example.org", now)                // registration's MaxInstanceEmails
	_, err = deployment.DB.Exec(t.Context(), saveClientAttempts, 10, visitorClient, now) // passwordreset's MaxClientRequests
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), saveLinkAttempts, 5, id, now) // passwordreset's MaxDailyLinks
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), saveVerificationAttempts, 10, id, now) // emailverification's MaxDailyLinks
	require.NoError(t, err)
	saveSendAttempts(t, deployment, servertest.MemberEmail, 200, now) // outgoingmessage's longSendLimit
	saveTestMessages(t, deployment, servertest.AdminEmail, dailyTestMessages, now)

	// ask makes one request each limit counts, and returns their statuses.
	ask := func() map[string]int {
		send := jsonRequest(t, http.MethodPost, api.URL.JoinPath(sendPath).String(), draftBody(account, "Lunch"))
		send.Header.Set("Idempotency-Key", uuid.New().String())
		return map[string]int{
			"sign-in":           answerOf(t, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)).status,
			"code":              answerOf(t, member, totpRequest(t, api, disablePath, "code", wrongCode(t, deployment, secret))).status,
			"registration":      answerOf(t, deployment.Client, linkRequest(t, api, "visitor@example.org")).status,
			"reset":             answerOf(t, deployment.Client, resetRequest(t, api, "nobody@example.org")).status,
			"verification link": answerOf(t, member, verificationRequest(t, api)).status,
			"send":              answerOf(t, member, send).status,
			"test message":      answerOf(t, deployment.Admin(t), testMessageRequest(t, api, "kate@example.org")).status,
		}
	}
	const refused = http.StatusTooManyRequests
	require.Equal(t, map[string]int{
		"sign-in": refused, "code": refused, "registration": refused, "reset": refused, "verification link": refused, "send": refused, "test message": refused,
	}, ask())

	// When the operator clears the limits.
	output := deployment.ClearLimits(t)

	// Then it says what each had counted, and each serves again.
	assert.Equal(t, clearLimitsOutput([8]int{pairFailures, dailyCodeFailures, 50, 10, 5, 10, 200, dailyTestMessages}), output)
	assert.Equal(t, 1, savedRows(t, deployment, "SELECT count(*) FROM transient.email_verification_links"))
	assert.Equal(t, map[string]int{
		"sign-in": http.StatusCreated, "code": http.StatusUnprocessableEntity, "registration": http.StatusOK,
		"reset": http.StatusAccepted, "verification link": http.StatusOK, "send": http.StatusCreated, "test message": http.StatusOK,
	}, ask())
}

// clear-limits with nothing to clear still prints every limit, each with 0:
// that limit was refusing nobody. Its run is in the audit log all the same.
func TestClearLimitsEmpty(t *testing.T) {
	t.Parallel()
	// Given a deployment whose limits have counted nothing.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	writers := noteWriters(t, deployment, "audit_events")

	// When
	output := deployment.ClearLimits(t)

	// Then
	assert.Equal(t, []string{"amplop clear-limits"}, writers())
	assert.Equal(t, clearLimitsOutput([8]int{}), output)
	rows, err := deployment.DB.Query(t.Context(), "SELECT occurred_at FROM audit_events WHERE action = 'limits-cleared'")
	require.NoError(t, err)
	recorded, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	require.NoError(t, err)
	require.Len(t, recorded, 1)
	assert.WithinDuration(t, deployment.Clock.Now(), recorded[0], 0)
}
