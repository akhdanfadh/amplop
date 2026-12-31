package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// Stopping the offer saves when, once, for the account that asks alone, and
// leaves its two-factor as it is, whatever state that is in.
func TestTOTPOfferStop(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T, m totpMember) {
		startEnrollment(t, m.api, m.client, servertest.MemberPassword)
	}
	for _, c := range []struct {
		name string
		// given brings the member's two-factor to c's state.
		given func(t *testing.T, m totpMember)
		want  string
	}{
		{"off", func(*testing.T, totpMember) {}, stoppedStatusBody("off", 0, false)},
		{"pending", start, stoppedStatusBody("pending", 0, false)},
		{"expired", func(t *testing.T, m totpMember) {
			start(t, m)
			m.deployment.Clock.Advance(enrollmentLifetime)
		}, stoppedStatusBody("expired", 0, false)},
		{"on", func(t *testing.T, m totpMember) {
			enrollTOTP(t, m.deployment, m.api, m.client, servertest.MemberPassword)
		}, stoppedStatusBody("on", backupSetSize, false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member whose two-factor is in c's state, and an
			// administrator.
			m := newMember(t)
			c.given(t, m)
			before := accountRows(t, m.deployment.DB, m.id)
			before["users"] = accountBesideOffer(t, m.deployment, m.id)
			admin := adminID(t, m.deployment)
			adminBefore := accountRows(t, m.deployment.DB, admin)
			stoppedAt := m.deployment.Clock.Now()

			// When they stop the offer.
			got := answerOf(t, m.client, stopOfferRequest(t, m.api))

			// Then the answer and the next read say so, and when is saved, and
			// nothing else.
			require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
			assert.JSONEq(t, c.want, string(got.body))
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assertTOTPStatus(t, m.api, m.client, c.want)
			assert.Equal(t, stoppedAt, offerStoppedAt(t, m.deployment, m.id))
			after := accountRows(t, m.deployment.DB, m.id)
			after["users"] = accountBesideOffer(t, m.deployment, m.id)
			assert.Equal(t, before, after)
			assert.Equal(t, adminBefore, accountRows(t, m.deployment.DB, admin))

			// And a repeat answers the same and keeps the first time.
			m.deployment.Clock.Advance(time.Minute)
			status, body := sendRequest(t, m.client, stopOfferRequest(t, m.api))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			assert.JSONEq(t, c.want, string(body))
			assert.Equal(t, stoppedAt, offerStoppedAt(t, m.deployment, m.id))
		})
	}
}

// A stop waits for a change that holds the member's row, and saves nothing
// when that change ended its session or deactivated the member: whoever knew
// the old password could otherwise stop the offer a recovery has just
// started again.
func TestTOTPOfferStopWaitsForMember(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]string{
		"a recovery": `WITH ended AS (DELETE FROM transient.sessions WHERE user_id = $1)
			UPDATE users SET totp_offer_stopped_at = NULL WHERE id = $1`,
		"a deactivation set in the database": deactivateMember,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a member whose row another transaction holds.
			m := newMember(t)
			holder := takeLocks(t, m.deployment, lockAccount, m.id)

			// When they stop the offer, and the holder makes its change meanwhile.
			var got awayAnswer
			sent := postgrestest.Blocked(t, m.deployment.DB, sendInto(&got, m.client, stopOfferRequest(t, m.api)), "the stop did not wait for the member's row")
			_, err := holder.Exec(t.Context(), change, m.id)
			require.NoError(t, err)
			changed := accountRows(t, holder, m.id)
			require.NoError(t, holder.Commit(t.Context()))
			require.NoError(t, postgrestest.Receive(t, sent, "the stop did not end"))

			// Then the browser is signed out, and the account is as the holder
			// left it.
			assertSessionRefused(t, got)
			assert.Equal(t, changed, accountRows(t, m.deployment.DB, m.id))
		})
	}
}

// accountBesideOffer returns, as JSON, the account with id without when its
// offer was stopped.
func accountBesideOffer(t *testing.T, deployment *servertest.Deployment, id int64) string {
	t.Helper()
	var saved string
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT (to_jsonb(u) - 'totp_offer_stopped_at')::text FROM users u WHERE id = $1", id).Scan(&saved))
	return saved
}

// stopOfferRequest returns a request to api to stop the two-factor offer.
func stopOfferRequest(t *testing.T, api *servertest.Copy) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(offerStopPath).String(), "")
}

// offerStoppedAt returns when the account with id stopped the offer, as
// saved.
func offerStoppedAt(t *testing.T, deployment *servertest.Deployment, id int64) time.Time {
	t.Helper()
	var at time.Time
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT totp_offer_stopped_at FROM users WHERE id = $1", id).Scan(&at))
	return at.UTC()
}
