package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// The status says how far an account's own setup is, how many backup codes
// are unused, and whether new ones wait to be saved. Every member's row has
// another account beside it, the administrator, whose authenticator and
// backup codes count for nothing in the answer. A setup is under way only for
// the session that started it, but every session is told that one ran out of
// time.
func TestTOTPStatus(t *testing.T) {
	t.Parallel()
	member := func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		return deployment, deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime}), deployment.Member(t)
	}
	check := func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
		checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, servertest.MemberPassword))
	}
	// elsewhere brings the account's two-factor to a state with given, from
	// another browser of theirs.
	elsewhere := func(given func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client)) func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) {
		return func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, _ *http.Client) {
			other, _ := signInAs(t, api, servertest.MemberEmail, "")
			given(t, deployment, api, other)
		}
	}
	replace := func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
		secret, _ := enrollTOTP(t, deployment, api, client, servertest.MemberPassword)
		deployment.Clock.Advance(time.Minute)
		shownCodesOf(t, answerOf(t, client, totpRequest(t, api, replacementPath, "code", deployment.AuthenticatorCode(t, secret))))
	}

	for _, c := range []struct {
		name string
		// account returns the deployment, a copy, and a client signed in as
		// the account that asks.
		account func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client)
		// given brings the account's two-factor to c's state.
		given func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client)
		want  string
	}{
		{"nothing started", member, func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) {}, totpStatusBody("off", 0, false)},
		{"started", member, func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			startEnrollment(t, api, client, servertest.MemberPassword)
		}, totpStatusBody("pending", 0, false)},
		{"started by an administrator who must finish", adminWithoutTOTP, func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			startEnrollment(t, api, client, firstAdminPassword)
		}, totpStatusBody("pending", 0, false)},
		{"code checked", member, check, totpStatusBody("pending", 0, true)},
		{"out of time", member, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			check(t, deployment, api, client)
			deployment.Clock.Advance(enrollmentLifetime)
		}, totpStatusBody("expired", 0, false)},
		{"code checked in another browser", member, elsewhere(check), totpStatusBody("off", 0, false)},
		{"out of time in another browser", member, elsewhere(func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, other *http.Client) {
			startEnrollment(t, api, other, servertest.MemberPassword)
			deployment.Clock.Advance(enrollmentLifetime)
		}), totpStatusBody("expired", 0, false)},
		{"on, one backup code used", member, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			_, backupCodes := enrollTOTP(t, deployment, api, client, servertest.MemberPassword)
			other := servertest.NewClient(t)
			startCodeSignIn(t, api, other, servertest.MemberEmail)
			status, body := sendRequest(t, other, codeRequest(t, api, backupCodes[0]))
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
		}, totpStatusBody("on", backupSetSize-1, false)},
		{"replacing the backup codes", member, replace, totpStatusBody("on", backupSetSize, true)},
		{"a replacement out of time", member, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			replace(t, deployment, api, client)
			deployment.Clock.Advance(enrollmentLifetime)
		}, totpStatusBody("on", backupSetSize, false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an account whose two-factor is c.name.
			deployment, api, client := c.account(t)
			c.given(t, deployment, api, client)

			// When they ask for its status.
			got := answerOf(t, client, jsonRequest(t, http.MethodGet, api.URL.JoinPath(totpPath).String(), ""))

			// Then the answer is c's.
			require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
			assert.JSONEq(t, c.want, string(got.body))
			assert.Empty(t, got.header.Values("Set-Cookie"))
		})
	}
}
