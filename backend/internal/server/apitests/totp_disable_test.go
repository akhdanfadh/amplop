package apitests

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// proofs are the two codes that turn two-factor off, by name.
var proofs = map[string]func(t *testing.T, m totpMember) string{
	"authenticator code": func(t *testing.T, m totpMember) string { return m.code(t) },
	"backup code":        func(_ *testing.T, m totpMember) string { return m.backupCodes[1] },
}

// Turning two-factor off removes the authenticator and every backup code,
// the ones waiting to be saved included, and starts a stopped offer again.
// Sessions stay, and so does the count of wrong codes. An administrator may
// turn it off as a member may.
func TestTOTPDisable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, role, proof string }{
		{"a member's authenticator code", "member", "authenticator code"},
		{"a member's backup code", "member", "backup code"},
		{"an administrator's authenticator code", "admin", "authenticator code"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an account of c's role with two-factor on, whose new backup
			// codes wait and which then sent a wrong code and stopped the offer;
			// and another administrator with two-factor on.
			m := newTOTPMember(t)
			_, err := m.deployment.DB.Exec(t.Context(), "UPDATE users SET role = $1 WHERE id = $2", c.role, m.id)
			require.NoError(t, err)
			m.replace(t)
			failedAt := m.deployment.Clock.Now()
			saveCodeFailures(t, m.deployment, m.id, 1, failedAt)
			m.deployment.Clock.Advance(time.Minute)
			offered := accountRows(t, m.deployment.DB, m.id)["users"]
			stopOffer(t, m.api, m.client)
			before := accountRows(t, m.deployment.DB, m.id)
			require.NotEqual(t, offered, before["users"])
			admin := adminID(t, m.deployment)
			adminBefore := accountRows(t, m.deployment.DB, admin)
			code := proofs[c.proof](t, m)

			// When they turn it off.
			got := answerOf(t, m.client, totpRequest(t, m.api, disablePath, "code", code))

			// Then nothing of it is left, setup is offered as the answer and the
			// next read say, and no other row changed, theirs or the other
			// administrator's.
			require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
			assert.JSONEq(t, totpStatusBody("off", 0, false), string(got.body))
			assertTOTPStatus(t, m.api, m.client, string(got.body))
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assertNotLogged(t, m.api, code)
			want := before
			want["users"] = offered
			for _, table := range []string{"user_totp", "totp_backup_codes", "transient.totp_waiting_backup_codes"} {
				require.NotEqual(t, noRows, before[table], "the account has no row in %s to check", table)
				want[table] = noRows
			}
			assert.Equal(t, want, accountRows(t, m.deployment.DB, m.id))
			assert.Equal(t, adminBefore, accountRows(t, m.deployment.DB, admin))

			// And a sign-in needs no code.
			signInAs(t, m.api, servertest.MemberEmail, "")
		})
	}
}

// Two-factor stays on for anyone without a code that amplop has not taken.
// Only a wrong code counts toward the limit.
func TestTOTPDisableRefused(t *testing.T) {
	t.Parallel()
	const (
		notOnProblem        = `{"type":"/api/v0/problems/totp-not-on","status":409,"title":"Authenticator not enabled","detail":"Two-factor authentication is not enabled for this account."}`
		invalidProofProblem = `{"type":"/api/v0/problems/invalid-totp-proof","status":422,"title":"Invalid second-factor proof","detail":"Enter a current authenticator code or an unused backup code.",
			"errors":[{"location":"body.code","message":"Enter a current authenticator code or an unused backup code."}]}`
	)
	for _, c := range []struct {
		name string
		// member returns the account that asks.
		member func(t *testing.T) totpMember
		// given brings its two-factor to c's state and returns the code to
		// send.
		given   func(t *testing.T, m totpMember) string
		problem string
		// counted is how many wrong codes the request counts.
		counted int
	}{
		{"off", newMember, func(*testing.T, totpMember) string { return "123456" }, notOnProblem, 0},
		{"an unfinished enrollment", newMember, func(t *testing.T, m totpMember) string {
			m.secret = startEnrollment(t, m.api, m.client, servertest.MemberPassword)
			return m.code(t)
		}, notOnProblem, 0},
		{"a wrong authenticator code", newTOTPMember, func(t *testing.T, m totpMember) string {
			return wrongCode(t, m.deployment, m.secret)
		}, invalidProofProblem, 1},
		{"a wrong backup code", newTOTPMember, func(*testing.T, totpMember) string { return "22222-22222" }, invalidProofProblem, 1},
		{"an authenticator code already used", newTOTPMember, func(t *testing.T, m totpMember) string {
			require.Equal(t, http.StatusCreated, signInWithCode(t, m.api, servertest.MemberEmail, m.code(t)))
			return m.code(t)
		}, invalidProofProblem, 1},
		{"a backup code already used", newTOTPMember, func(t *testing.T, m totpMember) string {
			require.Equal(t, http.StatusCreated, signInWithCode(t, m.api, servertest.MemberEmail, m.backupCodes[0]))
			return m.backupCodes[0]
		}, invalidProofProblem, 1},
		{"a secret that cannot be read", newTOTPMember, func(t *testing.T, m totpMember) string {
			_, err := m.deployment.DB.Exec(t.Context(), damageSecrets)
			require.NoError(t, err)
			return m.code(t)
		}, unexpectedProblem, 0},
		// No code is taken without a saved attempt, or guesses would go
		// uncounted while saving one fails.
		{"an attempt that cannot be saved", newTOTPMember, func(t *testing.T, m totpMember) string {
			// The attempt is written, and its commit refused.
			_, err := m.deployment.DB.Exec(t.Context(), refuseWrites+codeAttempts.refuseCommit())
			require.NoError(t, err)
			return m.code(t)
		}, unexpectedProblem, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an account whose two-factor is in c's state.
			m := c.member(t)
			code := c.given(t, m)
			before := accountRows(t, m.deployment.DB, m.id)

			// When they turn it off with c's code.
			request := totpRequest(t, m.api, disablePath, "code", code)
			if c.problem == unexpectedProblem {
				request = servertest.ExpectStatus(request, http.StatusInternalServerError)
			}
			got := answerOf(t, m.client, request)

			// Then the answer says why not, and nothing changed but the count.
			assertProblem(t, c.problem, got)
			assertOnlyCounted(t, m.deployment, m.id, before, codeAttempts, c.counted)
		})
	}

	t.Run("a backup code needs no readable secret", func(t *testing.T) {
		t.Parallel()
		// Given a member whose saved secret no key opens.
		m := newTOTPMember(t)
		_, err := m.deployment.DB.Exec(t.Context(), damageSecrets)
		require.NoError(t, err)

		// When they turn two-factor off with a backup code.
		status, body := sendRequest(t, m.client, totpRequest(t, m.api, disablePath, "code", m.backupCodes[0]))

		// Then it is off.
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assertTOTPStatus(t, m.api, m.client, totpStatusBody("off", 0, false))
	})

	t.Run("an attempt that cannot be given back", func(t *testing.T) {
		t.Parallel()
		// Given a member with nothing to turn off, and a database that refuses
		// to delete a code attempt.
		m := newMember(t)
		_, err := m.deployment.DB.Exec(t.Context(), refuseWrites+codeAttempts.refuseDelete())
		require.NoError(t, err)

		// When they turn two-factor off.
		got := answerOf(t, m.client, totpRequest(t, m.api, disablePath, "code", "123456"))

		// Then the answer is the refusal, and the operator can see what
		// failed.
		assertProblem(t, notOnProblem, got)
		logged := logLines(m.api.Logs(), `msg="TOTP attempt not released"`)
		require.Len(t, logged, 1)
		assert.Contains(t, logged[0], "level=WARN")
		assert.Contains(t, logged[0], "attempt_id=")
		assert.Contains(t, logged[0], "request_id=")
	})
}

// A turn-off that fails at one of its writes, at the read of its answer, or
// only at its commit removes nothing: two-factor stays on with every backup
// code, the one sent included, a stopped offer stays stopped, and the right
// code counts no guess. The operator can see what failed.
func TestTOTPDisableRollsBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		// fault is the SQL that makes the turn-off fail, and logged what the
		// log then says.
		name, proof, fault, logged string
		// counts is whether the count of this request's code shows anything:
		// a trigger that refuses to delete the attempt keeps it whatever
		// amplop does.
		counts bool
	}{
		{"clearing the stopped offer refused", "authenticator code",
			"CREATE TRIGGER refuse_write BEFORE UPDATE OF totp_offer_stopped_at ON users FOR EACH ROW EXECUTE FUNCTION refuse_write()",
			"remove TOTP factor: clear stopped TOTP offer: ERROR: write refused", true},
		{"deleting the factor refused", "authenticator code",
			"CREATE TRIGGER refuse_write BEFORE DELETE ON user_totp FOR EACH ROW EXECUTE FUNCTION refuse_write()",
			"remove TOTP factor: delete TOTP factor: ERROR: write refused", true},
		// The last write deletes the accepted code's attempt.
		{"last write refused", "authenticator code", codeAttempts.refuseDelete(), "clear TOTP turn-off attempt: ", false},
		// Of the turn-off's statements, only the status read names this column.
		{"status unreadable", "authenticator code",
			"ALTER TABLE transient.totp_waiting_backup_codes RENAME COLUMN expires_at TO gone",
			"read TOTP status: ", true},
		// The commit is refused on another table, which giving back an
		// attempt afterwards does not write.
		{"commit refused, authenticator code", "authenticator code", refuseFactorCommit, "write refused", true},
		{"commit refused, backup code", "backup code", refuseFactorCommit, "write refused", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member with two-factor on who stopped its offer, and a
			// database with c's fault.
			m := newTOTPMember(t)
			stopOffer(t, m.api, m.client)
			before := accountRows(t, m.deployment.DB, m.id)
			_, err := m.deployment.DB.Exec(t.Context(), refuseWrites+c.fault)
			require.NoError(t, err)

			// When they send the right code.
			request := totpRequest(t, m.api, disablePath, "code", proofs[c.proof](t, m))
			got := answerOf(t, m.client, servertest.ExpectStatus(request, http.StatusInternalServerError))

			// Then nothing changed, and the code, which was right, counts no
			// guess.
			assertProblem(t, unexpectedProblem, got)
			assert.Contains(t, m.api.Logs(), c.logged)
			if c.counts {
				assert.Zero(t, accountAttempts(t, m.deployment, codeAttempts, m.id))
			}
			after := accountRows(t, m.deployment.DB, m.id)
			after[codeAttempts.name] = before[codeAttempts.name]
			assert.Equal(t, before, after)
		})
	}
}

// A turn-off waits for a change that holds the member's row. One that
// deactivated the member leaves nothing to turn off, and the code, which
// was not checked, counts no guess.
func TestTOTPDisableWaitsForMember(t *testing.T) {
	t.Parallel()
	// Given a member with two-factor on, whose row another transaction holds.
	m := newTOTPMember(t)
	request := totpRequest(t, m.api, disablePath, "code", m.code(t))
	holder := takeLocks(t, m.deployment, lockAccount, m.id)

	// When they turn it off, and the holder deactivates them meanwhile.
	var got awayAnswer
	sent := postgrestest.Blocked(t, m.deployment.DB, sendInto(&got, m.client, request), "the turn-off did not wait for the member's row")
	_, err := holder.Exec(t.Context(), deactivateMember, m.id)
	require.NoError(t, err)
	changed := accountRows(t, holder, m.id)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, sent, "the turn-off did not end"))

	// Then the browser is signed out, and the account is as the holder left
	// it.
	assertSessionRefused(t, got)
	assert.Equal(t, changed, accountRows(t, m.deployment.DB, m.id))
}

// A turn-off whose client leaves once its right code was checked counts no
// guess, though the request has ended by the time the attempt is given
// back.
func TestTOTPDisableClientLeft(t *testing.T) {
	t.Parallel()
	// Given a member with two-factor on, and a turn-off with the right code
	// that waits to delete the factor, which it does once the code was
	// checked.
	m := newTOTPMember(t)
	before := accountRows(t, m.deployment.DB, m.id)
	takeLocks(t, m.deployment, "SELECT FROM user_totp WHERE user_id = $1 FOR UPDATE", m.id)
	request, leave := context.WithCancel(t.Context())
	defer leave()
	var got awayAnswer
	sent := postgrestest.Blocked(t, m.deployment.DB,
		sendInto(&got, m.client, totpRequest(t, m.api, disablePath, "code", m.code(t)).WithContext(request)),
		"the turn-off did not wait for the factor")
	require.Equal(t, 1, accountAttempts(t, m.deployment, codeAttempts, m.id))

	// When its client leaves.
	leave()
	require.ErrorIs(t, postgrestest.Receive(t, sent, "the client did not leave"), context.Canceled)

	// Then, once the server is done with the request, nothing changed and no
	// guess counts.
	require.Eventually(t, func() bool {
		return len(logLines(m.api.Logs(), "msg=request method=POST path="+disablePath+" ")) == 1
	}, signInWait, signInPoll, "the turn-off did not end")
	assert.Equal(t, before, accountRows(t, m.deployment.DB, m.id))
}
