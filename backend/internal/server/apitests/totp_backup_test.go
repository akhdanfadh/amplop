package apitests

import (
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// replace makes new backup codes wait with the authenticator's code, and
// returns what the answer shows.
func (m totpMember) replace(t *testing.T) shownCodes {
	t.Helper()
	return shownCodesOf(t, answerOf(t, m.client, totpRequest(t, m.api, replacementPath, "code", m.code(t))))
}

// A replacement shows new backup codes once and leaves the old ones in use
// until the member says the new ones are saved. The finish then swaps them.
func TestTOTPBackupReplacement(t *testing.T) {
	t.Parallel()

	t.Run("the new codes wait while the old ones work", func(t *testing.T) {
		t.Parallel()
		// Given a member with two-factor on who sent a wrong code a minute
		// ago.
		m := newTOTPMember(t)
		failedAt := m.deployment.Clock.Now().Add(-time.Minute)
		saveCodeFailures(t, m.deployment, m.id, 1, failedAt)
		before := accountRows(t, m.deployment.DB, m.id)
		code := m.code(t)

		// When they send the authenticator's code.
		got := answerOf(t, m.client, totpRequest(t, m.api, replacementPath, "code", code))

		// Then ten new codes wait to be saved, for as long as an enrollment's
		// would, with no copy that could show them again.
		shown := shownCodesOf(t, got)
		var hashes []string
		var kept bool
		var expiresAt time.Time
		require.NoError(t, m.deployment.DB.QueryRow(t.Context(),
			"SELECT code_hashes, key_id IS NOT NULL OR codes_ciphertext IS NOT NULL, expires_at FROM totp_waiting_backup_codes WHERE user_id = $1", m.id).Scan(&hashes, &kept, &expiresAt))
		assert.Len(t, hashes, len(shown.BackupCodes))
		assert.False(t, kept)
		assert.Equal(t, m.deployment.Clock.Now().Add(enrollmentLifetime), expiresAt.UTC())
		assertTOTPStatus(t, m.api, m.client, totpStatusBody("on", len(m.backupCodes), true))

		// And the code cannot be used again, only the wrong one counts, and
		// the rest of the account is as it was.
		assert.Equal(t, codeStep(m.deployment.Clock.Now()), savedStep(t, m.deployment, m.id))
		after := accountRows(t, m.deployment.DB, m.id)
		for _, table := range []string{"totp_attempts", "totp_backup_codes", "sessions", "users"} {
			assert.Equal(t, before[table], after[table], table)
		}

		// And an old code still signs in, and a new one does not yet.
		assertNotLogged(t, m.api, append(shown.BackupCodes, code, shown.Token)...)
		assert.Equal(t, http.StatusUnprocessableEntity, signInWithCode(t, m.api, servertest.MemberEmail, shown.BackupCodes[0]))
		assert.Equal(t, http.StatusCreated, signInWithCode(t, m.api, servertest.MemberEmail, m.backupCodes[0]))
	})

	t.Run("a second one replaces the codes that wait", func(t *testing.T) {
		t.Parallel()
		// Given a member whose new codes wait.
		m := newTOTPMember(t)
		first := m.replace(t)
		m.deployment.Clock.Advance(time.Minute)

		// When they make another set.
		second := m.replace(t)

		// Then only the second set can still be saved.
		assertProblem(t, notWaitingProblem, answerOf(t, m.client, totpRequest(t, m.api, replacementFinishPath, "token", first.Token)))
		status, body := sendRequest(t, m.client, totpRequest(t, m.api, replacementFinishPath, "token", second.Token))
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
	})

	t.Run("the finish swaps them", func(t *testing.T) {
		t.Parallel()
		// Given a member who used one of the old codes, and whose new ones
		// wait.
		m := newTOTPMember(t)
		require.Equal(t, http.StatusCreated, signInWithCode(t, m.api, servertest.MemberEmail, m.backupCodes[0]))
		shown := m.replace(t)
		before := accountRows(t, m.deployment.DB, m.id)

		// When they say the new ones are saved.
		got := answerOf(t, m.client, totpRequest(t, m.api, replacementFinishPath, "token", shown.Token))

		// Then the whole new set is in use, and no other row changed.
		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.JSONEq(t, totpStatusBody("on", len(shown.BackupCodes), false), string(got.body))
		assert.Empty(t, got.header.Values("Set-Cookie"))
		assertTOTPStatus(t, m.api, m.client, totpStatusBody("on", len(shown.BackupCodes), false))
		assertNotLogged(t, m.api, shown.Token)
		after := accountRows(t, m.deployment.DB, m.id)
		assert.Equal(t, noRows, after["totp_waiting_backup_codes"])
		for _, table := range []string{"user_totp", "totp_attempts", "sessions", "users"} {
			assert.Equal(t, before[table], after[table], table)
		}

		// And a new code signs in, and an unused old one no longer does.
		assert.Equal(t, http.StatusCreated, signInWithCode(t, m.api, servertest.MemberEmail, shown.BackupCodes[0]))
		assert.Equal(t, http.StatusUnprocessableEntity, signInWithCode(t, m.api, servertest.MemberEmail, m.backupCodes[1]))
	})
}

// Two accounts can have new codes waiting at once: one that saves theirs
// changes nothing of the other's.
func TestTOTPBackupReplacementOtherAccount(t *testing.T) {
	t.Parallel()
	// Given a member whose new codes wait, and an administrator whose new
	// codes wait too.
	m := newTOTPMember(t)
	shown := m.replace(t)
	admin := adminID(t, m.deployment)
	_, err := m.deployment.DB.Exec(t.Context(),
		"INSERT INTO totp_waiting_backup_codes (user_id, code_hashes, token_hash, expires_at) SELECT $1, code_hashes, sha256('another token'), expires_at FROM totp_waiting_backup_codes WHERE user_id = $2", admin, m.id)
	require.NoError(t, err)
	before := accountRows(t, m.deployment.DB, admin)
	require.NotEqual(t, noRows, before["totp_backup_codes"], "the administrator has no codes in use to check")

	// When the member says theirs are saved.
	got := answerOf(t, m.client, totpRequest(t, m.api, replacementFinishPath, "token", shown.Token))

	// Then the administrator's waiting codes, and the ones in use, stay.
	require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
	assert.Equal(t, before, accountRows(t, m.deployment.DB, admin))
}

// Backup codes are replaced only with two-factor on, by a code the
// authenticator shows and amplop has not taken, and swapped only with the
// newest token, in time and once. Only a wrong code counts toward the
// limit.
func TestTOTPBackupReplacementRefused(t *testing.T) {
	t.Parallel()
	const (
		notOnProblem       = `{"type":"/api/v0/problems/totp-not-on","status":409,"title":"Authenticator not enabled","detail":"Turn on two-factor authentication before replacing backup codes."}`
		invalidCodeProblem = `{"type":"/api/v0/problems/invalid-totp-code","status":422,"title":"Invalid authenticator code","detail":"Enter a current code from your authenticator app.",
			"errors":[{"location":"body.code","message":"Enter a current code from your authenticator app."}]}`
	)
	// 32 bytes, as a real token is.
	otherToken := base64.RawURLEncoding.EncodeToString(make([]byte, 32))

	for _, c := range []struct {
		name   string
		member func(t *testing.T) totpMember
		// given brings the member's two-factor to c's state and returns the
		// request to send.
		given   func(t *testing.T, m totpMember) *http.Request
		problem string
		// counted is how many wrong codes the request counts.
		counted int
	}{
		{"off", newMember, func(t *testing.T, m totpMember) *http.Request {
			return totpRequest(t, m.api, replacementPath, "code", "123456")
		}, notOnProblem, 0},
		{"an unfinished enrollment", newMember, func(t *testing.T, m totpMember) *http.Request {
			m.secret = startEnrollment(t, m.api, m.client, servertest.MemberPassword)
			return totpRequest(t, m.api, replacementPath, "code", m.code(t))
		}, notOnProblem, 0},
		{"a wrong code", newTOTPMember, func(t *testing.T, m totpMember) *http.Request {
			return totpRequest(t, m.api, replacementPath, "code", wrongCode(t, m.deployment, m.secret))
		}, invalidCodeProblem, 1},
		{"a code already used to sign in", newTOTPMember, func(t *testing.T, m totpMember) *http.Request {
			require.Equal(t, http.StatusCreated, signInWithCode(t, m.api, servertest.MemberEmail, m.code(t)))
			return totpRequest(t, m.api, replacementPath, "code", m.code(t))
		}, invalidCodeProblem, 1},
		{"a backup code is refused as input", newTOTPMember, func(t *testing.T, m totpMember) *http.Request {
			return totpRequest(t, m.api, replacementPath, "code", m.backupCodes[0])
		}, longCodeProblem, 0},
		{"finish, off", newMember, func(t *testing.T, m totpMember) *http.Request {
			return totpRequest(t, m.api, replacementFinishPath, "token", otherToken)
		}, notOnProblem, 0},
		{"finish, an unfinished enrollment", newMember, func(t *testing.T, m totpMember) *http.Request {
			_, token := checkEnrollmentCode(t, m.deployment, m.api, m.client, startEnrollment(t, m.api, m.client, servertest.MemberPassword))
			return totpRequest(t, m.api, replacementFinishPath, "token", token)
		}, notOnProblem, 0},
		{"finish, another token", newTOTPMember, func(t *testing.T, m totpMember) *http.Request {
			m.replace(t)
			return totpRequest(t, m.api, replacementFinishPath, "token", otherToken)
		}, notWaitingProblem, 0},
		{"finish, too late", newTOTPMember, func(t *testing.T, m totpMember) *http.Request {
			token := m.replace(t).Token
			m.deployment.Clock.Advance(enrollmentLifetime)
			return totpRequest(t, m.api, replacementFinishPath, "token", token)
		}, notWaitingProblem, 0},
		{"finish, finished before", newTOTPMember, func(t *testing.T, m totpMember) *http.Request {
			token := m.replace(t).Token
			status, body := sendRequest(t, m.client, totpRequest(t, m.api, replacementFinishPath, "token", token))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			return totpRequest(t, m.api, replacementFinishPath, "token", token)
		}, notWaitingProblem, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member whose two-factor is in c's state.
			m := c.member(t)
			request := c.given(t, m)
			before := accountRows(t, m.deployment.DB, m.id)

			// When they send c's request.
			got := answerOf(t, m.client, request)

			// Then the answer says why not, and nothing changed but the count.
			assertProblem(t, c.problem, got)
			assertOnlyCounted(t, m.deployment, m.id, before, "totp_attempts", c.counted)
		})
	}
}

// A replacement, or its finish, that fails at its last write or only at its
// commit changes nothing: the old codes stay in use, codes that waited
// still do, and a right code counts no guess.
func TestTOTPBackupReplacementRollsBack(t *testing.T) {
	t.Parallel()
	replacement := func(t *testing.T, m totpMember) *http.Request {
		return totpRequest(t, m.api, replacementPath, "code", m.code(t))
	}
	finish := func(t *testing.T, m totpMember) *http.Request {
		return totpRequest(t, m.api, replacementFinishPath, "token", m.replace(t).Token)
	}
	for _, c := range []struct {
		name    string
		request func(t *testing.T, m totpMember) *http.Request
		trigger string
		// counts is whether the count of this request's code shows anything:
		// a trigger that refuses to delete the attempt keeps it whatever
		// amplop does.
		counts bool
	}{
		// The last write deletes the accepted code's attempt.
		{"replacement, last write refused", replacement, refuseAttemptDelete, false},
		// The commit is refused on another table, which giving back an
		// attempt afterwards does not write.
		{"replacement, commit refused", replacement, "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON totp_waiting_backup_codes DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()", true},
		// The last writes save the new codes.
		{"finish, last write refused", finish, "CREATE TRIGGER refuse_write BEFORE INSERT ON totp_backup_codes FOR EACH ROW EXECUTE FUNCTION refuse_write()", true},
		{"finish, commit refused", finish, "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON totp_backup_codes DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member with two-factor on, and a database that refuses
			// the end of c's request.
			m := newTOTPMember(t)
			request := c.request(t, m)
			before := accountRows(t, m.deployment.DB, m.id)
			_, err := m.deployment.DB.Exec(t.Context(), refuseWrites+c.trigger)
			require.NoError(t, err)

			// When they send it.
			got := answerOf(t, m.client, servertest.ExpectStatus(request, http.StatusInternalServerError))

			// Then nothing changed, and a code, which was right, counts no
			// guess.
			assertProblem(t, unexpectedProblem, got)
			if c.counts {
				assert.Zero(t, rowsOf(t, m.deployment, "totp_attempts", m.id))
			}
			after := accountRows(t, m.deployment.DB, m.id)
			after["totp_attempts"] = before["totp_attempts"]
			assert.Equal(t, before, after)
		})
	}
}

// A finish waits for a change that holds the member's row. One that
// deactivated the member leaves no codes to swap.
func TestTOTPBackupReplacementWaitsForMember(t *testing.T) {
	t.Parallel()
	// Given a member whose new codes wait, and whose row another transaction
	// holds.
	m := newTOTPMember(t)
	request := totpRequest(t, m.api, replacementFinishPath, "token", m.replace(t).Token)
	holder := takeLocks(t, m.deployment, lockAccount, m.id)

	// When they finish, and the holder deactivates them meanwhile.
	var got awayAnswer
	sent := postgrestest.Blocked(t, m.deployment.DB, sendInto(&got, m.client, request), "the finish did not wait for the member's row")
	_, err := holder.Exec(t.Context(), deactivateMember, m.id)
	require.NoError(t, err)
	changed := accountRows(t, holder, m.id)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, sent, "the finish did not end"))

	// Then the browser is signed out, and the account is as the holder left
	// it.
	assertSessionRefused(t, got)
	assert.Equal(t, changed, accountRows(t, m.deployment.DB, m.id))
}

// A code attempt removes the account's attempts that no limit counts any
// more, and no other account's.
func TestTOTPCodeAttemptsExpire(t *testing.T) {
	t.Parallel()
	// Given a member and an administrator, each with an attempt that has
	// just left the longer limit's window (longLimit in identity/totp) and
	// one still in it.
	m := newTOTPMember(t)
	admin := adminID(t, m.deployment)
	left := m.deployment.Clock.Now().Add(-24 * time.Hour)
	counted := left.Add(time.Second)
	for _, user := range []int64{m.id, admin} {
		saveCodeFailures(t, m.deployment, user, 1, left)
		saveCodeFailures(t, m.deployment, user, 1, counted)
	}
	adminBefore := accountRows(t, m.deployment.DB, admin)

	// When the member sends a wrong code.
	got := answerOf(t, m.client, totpRequest(t, m.api, replacementPath, "code", wrongCode(t, m.deployment, m.secret)))

	// Then of theirs only the old one is gone, and the new one counts.
	require.Equal(t, http.StatusUnprocessableEntity, got.status, "body: %s", got.body)
	assert.Zero(t, codeAttemptsAt(t, m.deployment, m.id, left))
	assert.Equal(t, 1, codeAttemptsAt(t, m.deployment, m.id, counted))
	assert.Equal(t, 2, rowsOf(t, m.deployment, "totp_attempts", m.id))
	assert.Equal(t, adminBefore, accountRows(t, m.deployment.DB, admin))
}

// The worker's cleanup deletes backup codes that stopped waiting an hour or
// more ago, an enrollment's and a replacement's, through more than one
// batch, and keeps the rest. The expired enrollment itself stays, so its
// member still learns that it expired, and can start again.
func TestTOTPWaitingCodesCleanup(t *testing.T) {
	t.Parallel()
	// Given a member whose enrollment, its code checked, expired an hour
	// ago.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All, RequestTimeout: enrollmentTime})
	client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
	secret := startEnrollment(t, api, client, servertest.MemberPassword)
	checkEnrollmentCode(t, deployment, api, client, secret)
	deployment.Clock.Advance(enrollmentLifetime + time.Hour)
	before := accountRows(t, deployment.DB, member)
	require.NotEqual(t, noRows, before["totp_waiting_backup_codes"])

	// And as many replacements as one batch deletes (totp's cleanupBatch)
	// whose codes stopped waiting then too, one whose codes stopped within
	// the hour, and one whose codes still wait, each of a member with a
	// backup code in use.
	now := deployment.Clock.Now()
	for _, c := range []struct {
		name      string
		n         int
		expiresAt time.Time
	}{
		{"expired", 1000, now.Add(-time.Hour)},
		{"just expired", 1, now.Add(-59 * time.Minute)},
		{"live", 1, now.Add(time.Minute)},
	} {
		_, err := deployment.DB.Exec(t.Context(), `WITH added AS (
				INSERT INTO users (email, password_hash, role, created_at)
				SELECT replace($1::text, ' ', '-') || n || '@example.org', 'unused', 'member', $3::timestamptz FROM generate_series(1, $2) AS n RETURNING id),
			factors AS (
				INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id)
				SELECT id, '1', 'ciphertext', $3, $3, gen_random_uuid() FROM added RETURNING user_id),
			codes AS (INSERT INTO totp_backup_codes (user_id, code_hash) SELECT user_id, 'in use' FROM factors)
			INSERT INTO totp_waiting_backup_codes (user_id, code_hashes, token_hash, expires_at)
			SELECT user_id, ARRAY[$1::text], sha256('token'), $4 FROM factors`, c.name, c.n, now, c.expiresAt)
		require.NoError(t, err)
	}
	inUse, factors := countRows(t, deployment, "totp_backup_codes"), countRows(t, deployment, "user_totp")

	// When the cleanup's schedule fires.
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), waitingCodesCleanup)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	// Then only those last two sets are left, and no other row went.
	rows, err := deployment.DB.Query(t.Context(), "SELECT code_hashes[1] FROM totp_waiting_backup_codes")
	require.NoError(t, err)
	kept, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"just expired", "live"}, kept)
	assert.Equal(t, inUse, countRows(t, deployment, "totp_backup_codes"))
	assert.Equal(t, factors, countRows(t, deployment, "user_totp"))
	before["totp_waiting_backup_codes"] = noRows
	assert.Equal(t, before, accountRows(t, deployment.DB, member))

	// And the member still reads that the enrollment expired, and starts
	// again with a new secret.
	assertTOTPStatus(t, api, client, totpStatusBody("expired", 0, false))
	assert.NotEqual(t, secret, startEnrollment(t, api, client, servertest.MemberPassword))
}
