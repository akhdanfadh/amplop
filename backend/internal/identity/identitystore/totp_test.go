package identitystore

import (
	"errors"
	"math"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/totp"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// A second write of a member's factor waits for the first, even while the
// member has no factor row to lock yet, and then reads what it committed.
func TestUpdateTOTPSerializes(t *testing.T) {
	// Given a member's first factor write, held before it saves.
	f := newMemberAccounts(t)
	written := func(lastStep int64) *totp.Factor {
		return &totp.Factor{Secret: encryption.SealedFrom("1", []byte("ciphertext")), LastStep: lastStep, StartedAt: fixtureTime}
	}
	finish := postgrestest.HoldInCallback(t, f.conn, func(pause func() error) error {
		return f.db.UpdateTOTP(t.Context(), memberid.From(f.member), func(totp.Record) (totp.Change, error) {
			return totp.Change{Factor: written(1)}, pause()
		})
	})

	// When a second write runs beside it, and the first commits.
	var read *totp.Factor
	second := postgrestest.Blocked(t, f.db.pool, func() error {
		return f.db.UpdateTOTP(t.Context(), memberid.From(f.member), func(current totp.Record) (totp.Change, error) {
			read = current.Factor
			return totp.Change{Factor: written(2)}, nil
		})
	}, "the second write did not wait for the first")
	require.NoError(t, finish())
	require.NoError(t, postgrestest.Receive(t, second, "the second write did not end"))

	// Then it read the first's factor, and its own is saved.
	require.NotNil(t, read, "the second write read no factor")
	assert.Equal(t, int64(1), read.LastStep)
	var saved int64
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT last_step FROM user_totp WHERE user_id = $1", f.member).Scan(&saved))
	assert.Equal(t, int64(2), saved)
}

// A cancel waits for a transaction that holds the member's row, e.g. a
// finish of the same enrollment, and is asked about the factor as that one
// left it, so it never deletes a factor confirmed meanwhile.
func TestCancelTOTPWaitsForMember(t *testing.T) {
	// Given a member's enrollment, and a side transaction that holds their
	// row.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, gen_random_uuid())", f.member, fixtureTime)
	require.NoError(t, err)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE id = $1 FOR UPDATE", f.member)
	require.NoError(t, err)

	// When the enrollment is cancelled, and the holder confirms the factor.
	refused := errors.New("cancel refused by the test")
	var checked *totp.Factor
	cancelled := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.CancelTOTP(t.Context(), memberid.From(f.member), func(current *totp.Factor) error {
			checked = current
			return refused
		})
		return err
	}, "the cancel did not wait for the member's row")
	_, err = holder.Exec(t.Context(), "UPDATE user_totp SET confirmed_at = $2 WHERE user_id = $1", f.member, fixtureTime)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))

	// Then it was asked about the confirmed factor, which its refusal keeps.
	require.ErrorIs(t, postgrestest.Receive(t, cancelled, "the cancel did not end"), refused)
	require.NotNil(t, checked)
	assert.NotNil(t, checked.ConfirmedAt, "the cancel checked the factor as it was before the wait")
	var kept bool
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM user_totp WHERE user_id = $1)", f.member).Scan(&kept))
	assert.True(t, kept)
}

// A turn-off writes users, to clear a stopped offer, before it deletes the
// factor: while that write waits, another transaction can still lock the
// factor.
func TestDisableTOTPWritesUsersFirst(t *testing.T) {
	// Given a member with two-factor on, and a transaction whose lock on users
	// an update waits for: SHARE ROW EXCLUSIVE conflicts with the ROW EXCLUSIVE
	// an UPDATE takes (PostgreSQL, "Explicit Locking").
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, $2, gen_random_uuid())", f.member, fixtureTime)
	require.NoError(t, err)
	holder, err := f.db.pool.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE")
	require.NoError(t, err)

	// When a turn-off waits to write users.
	disabled := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.DisableTOTP(t.Context(), memberid.From(f.member), 0, func(totp.DisableState) error { return nil })
		return err
	}, "the turn-off did not wait to write users")

	// Then it has not deleted the factor, whose row is free.
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM user_totp WHERE user_id = $1 FOR UPDATE NOWAIT", f.member)
	require.NoError(t, err, "the turn-off deleted the factor before it wrote users")

	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, disabled, "the turn-off did not end"))
}

// A stop, a cancel, and a status read that fail at a statement return an
// error that names it, and leave every row as it was: a stop whose answer
// can't be read saves no stop.
func TestTOTPOfferAndStatusFail(t *testing.T) {
	const statusUnreadable = "ALTER TABLE transient.totp_waiting_backup_codes RENAME COLUMN expires_at TO gone"
	stop := func(t *testing.T, f memberAccounts, session uuid.UUID) error {
		_, err := f.db.StopTOTPOffer(t.Context(), memberid.From(f.member), session, fixtureTime)
		return err
	}
	for _, c := range []struct {
		name string
		// fault is the SQL that makes one statement of call fail.
		fault string
		call  func(t *testing.T, f memberAccounts, session uuid.UUID) error
		want  string
	}{
		{"stop, session unreadable", "ALTER TABLE transient.sessions RENAME COLUMN id TO gone", stop, "read stopping session: "},
		{"stop, offer unreadable", "ALTER TABLE users RENAME COLUMN totp_offer_stopped_at TO gone", stop, "read stopped TOTP offer: "},
		{"stop, write refused", `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'write refused'; END $$;
			CREATE TRIGGER refuse_write BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION refuse_write()`, stop, "stop TOTP offer: ERROR: write refused"},
		{"stop, status unreadable", statusUnreadable, stop, "read TOTP status: "},
		{"cancel, status unreadable", statusUnreadable, func(t *testing.T, f memberAccounts, _ uuid.UUID) error {
			_, err := f.db.CancelTOTP(t.Context(), memberid.From(f.member), func(*totp.Factor) error { return nil })
			return err
		}, "read TOTP status: "},
		{"read, status unreadable", statusUnreadable, func(t *testing.T, f memberAccounts, _ uuid.UUID) error {
			_, err := f.db.ReadTOTPStatus(t.Context(), memberid.From(f.member))
			return err
		}, "read TOTP status: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a signed-in member with an enrollment under way, whose offer
			// is not stopped, and a database with c's fault.
			f := newMemberAccounts(t)
			state := sessionOf("current")
			insertSession(t, f.db.pool, memberid.From(f.member), state)
			var session uuid.UUID
			require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT id FROM transient.sessions WHERE token_hash = $1", state.TokenHash[:]).Scan(&session))
			_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, $3)", f.member, fixtureTime, session)
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), c.fault)
			require.NoError(t, err)
			// Read after the fault, since a renamed column shows in it.
			before := memberSnapshot(t, f.conn, f.member)

			// When
			err = c.call(t, f, session)

			// Then
			require.ErrorContains(t, err, c.want)
			assert.Equal(t, before, memberSnapshot(t, f.conn, f.member))
		})
	}
}

// The cleanup of waiting backup codes deletes the sets that ended at or
// before its cutoff, at most limit at a time, and leaves a set another
// transaction holds for a later call.
func TestExpiredTOTPWaitingCodes(t *testing.T) {
	// Given members whose sets ended at, before, and after the cutoff, one of
	// them held by another transaction.
	f := newMemberAccounts(t)
	cutoff := fixtureTime
	for name, endedAt := range map[string]time.Time{
		"at": cutoff, "before": cutoff.Add(-time.Hour), "held": cutoff.Add(-2 * time.Hour), "after": cutoff.Add(time.Second),
	} {
		_, err := f.conn.Exec(t.Context(), `WITH added AS (
				INSERT INTO users (email, password_hash, role, created_at) VALUES ($1 || '@example.com', 'unused', 'member', $2) RETURNING id),
			factor AS (
				INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at, session_id) SELECT id, '1', 'ciphertext', $2, gen_random_uuid() FROM added RETURNING user_id)
			INSERT INTO transient.totp_waiting_backup_codes (user_id, code_hashes, token_hash, expires_at)
			SELECT user_id, ARRAY['a hash'], sha256($1::text::bytea), $2 FROM factor`, name, endedAt)
		require.NoError(t, err)
	}
	left := func() []string {
		rows, err := f.db.pool.Query(t.Context(), "SELECT split_part(email, '@', 1) FROM users JOIN transient.totp_waiting_backup_codes ON user_id = id")
		require.NoError(t, err)
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, err)
		return names
	}
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after the test's own rollback it reports the transaction closed.
	_, err = holder.Exec(t.Context(),
		"SELECT 1 FROM transient.totp_waiting_backup_codes WHERE user_id = (SELECT id FROM users WHERE email = 'held@example.com') FOR UPDATE")
	require.NoError(t, err)

	// When the cleanup runs one set at a time, until it deletes none.
	var batches []int
	for range 3 {
		var deleted int
		err := postgrestest.NotBlocked(t, f.db.pool, func() (err error) {
			deleted, err = f.db.DeleteExpiredTOTPWaitingCodes(t.Context(), cutoff, 1)
			return err
		}, "the cleanup waited for the held set")
		require.NoError(t, err)
		batches = append(batches, deleted)
	}

	// Then the two free sets that ended go, the held and the later one stay,
	// and the held one goes once released.
	assert.Equal(t, []int{1, 1, 0}, batches)
	assert.ElementsMatch(t, []string{"held", "after"}, left())
	require.NoError(t, holder.Rollback(t.Context()))
	// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
	deleted, err := f.db.DeleteExpiredTOTPWaitingCodes(t.Context(), cutoff, math.MaxInt)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, []string{"after"}, left())
}
