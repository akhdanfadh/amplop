package identitystore

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

// uniqueViolation is PostgreSQL's error code for a duplicate key.
const uniqueViolation = "23505"

// systemEmailAdmin adds the administrator who saves settings in a test.
func systemEmailAdmin(t *testing.T, conn *pgx.Conn) int64 {
	t.Helper()

	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now()) RETURNING id").Scan(&id))
	return id
}

// auditEvent is one audit_events row without its time.
type auditEvent struct {
	Action string
	Actor  *int64
	Target *int64
}

// auditEvents lists every audit event, oldest first.
func auditEvents(t *testing.T, conn *pgx.Conn) []auditEvent {
	t.Helper()

	rows, err := conn.Query(t.Context(), "SELECT action, actor_user_id, target_user_id FROM audit_events ORDER BY id")
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[auditEvent])
	require.NoError(t, err)
	return events
}

// savedBy is the event a settings save records: an actor and no account.
func savedBy(actor int64) auditEvent {
	return auditEvent{Action: "system-email-saved", Actor: &actor}
}

// systemEmailSavedAt is when the storage tests' saves happen.
var systemEmailSavedAt = time.Date(2026, 10, 30, 10, 0, 0, 0, time.UTC)

func TestSystemEmailUpdate(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	tested := time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)
	want := systememail.Record{
		Server:      systememail.Server{Host: "smtp.example.com", Port: 465, Security: systememail.SecurityTLS, Username: "amplop"},
		Password:    &systememail.Password{KeyID: "1", Ciphertext: []byte("sealed")},
		FromAddress: "amplop@example.com", FromName: "amplop", TestedAt: &tested,
		Revision: 99, // Storage clears the tested time and numbers the revisions.
	}

	require.NoError(t, db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(current *systememail.Record) (systememail.Change, error) {
		assert.Nil(t, current)
		return systememail.Change{Record: want, At: systemEmailSavedAt}, nil
	}))
	var got *systememail.Record
	require.NoError(t, db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(current *systememail.Record) (systememail.Change, error) {
		got = current
		return systememail.Change{Record: systememail.Record{Server: systememail.Server{Host: "localhost", Port: 1025, Security: systememail.SecurityNone}, FromAddress: "amplop@localhost", FromName: "amplop"}, At: systemEmailSavedAt}, nil
	}))
	var rows int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM system_email").Scan(&rows))

	require.NotNil(t, got)
	want.TestedAt, want.Revision = nil, 1
	assert.Equal(t, &want, got, "the update sees the saved record, untested, as the first revision")
	assert.Equal(t, 1, rows, "saves replace the one row")
	replaced, err := db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	require.NotNil(t, replaced)
	assert.Equal(t, "localhost", replaced.Host)
	assert.Nil(t, replaced.Password)
	assert.Equal(t, int64(2), replaced.Revision)
	assert.Equal(t, []time.Time{systemEmailSavedAt, systemEmailSavedAt}, auditTimes(t, conn, "system-email-saved"), "each save is audited at its time")
}

// Two first saves have no row to lock; the table lock still makes the second
// wait and then see the first one's record.
func TestSystemEmailUpdateSerializes(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	first := systememail.Record{Server: systememail.Server{Host: "first.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
	var seen *systememail.Record

	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		return db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(*systememail.Record) (systememail.Change, error) {
			return systememail.Change{Record: first, At: systemEmailSavedAt}, pause()
		})
	})
	var read *systememail.Record
	err := postgrestest.NotBlocked(t, conn, func() (err error) {
		read, err = db.ReadSystemEmail(t.Context())
		return err
	}, "reads stay available while a save holds the lock")
	require.NoError(t, err, "reads stay available while a save holds the lock")
	assert.Nil(t, read)
	secondDone := postgrestest.Blocked(t, conn, func() error {
		return db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(current *systememail.Record) (systememail.Change, error) {
			seen = current
			return systememail.Change{Record: first, At: systemEmailSavedAt}, nil
		})
	}, "second save did not wait on the table lock")
	firstErr := finish()

	require.NoError(t, firstErr)
	require.NoError(t, <-secondDone)
	first.Revision = 1
	assert.Equal(t, &first, seen)
	assert.Equal(t, []auditEvent{savedBy(admin), savedBy(admin)}, auditEvents(t, conn))
}

// A rejected save changes nothing and writes no audit event.
func TestSystemEmailSaveRejected(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	original := systememail.Record{Server: systememail.Server{Host: "smtp.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
	require.NoError(t, db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(*systememail.Record) (systememail.Change, error) {
		return systememail.Change{Record: original, At: systemEmailSavedAt}, nil
	}))

	err := db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(*systememail.Record) (systememail.Change, error) {
		return systememail.Change{}, systememail.ErrPasswordRequired
	})
	require.ErrorIs(t, err, systememail.ErrPasswordRequired)

	got, err := db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	original.Revision = 1
	assert.Equal(t, &original, got, "a rejected save is not a revision")
	assert.Equal(t, []auditEvent{savedBy(admin)}, auditEvents(t, conn), "only the first save is audited")
}

// The settings and their audit event commit together: when either write or
// the commit fails, the earlier settings stay and no new event is recorded.
func TestSystemEmailSaveFailure(t *testing.T) {
	for _, c := range []struct{ name, trigger string }{
		{"audit", "CREATE TRIGGER reject_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION reject_system_email()"},
		{"commit", "CREATE CONSTRAINT TRIGGER reject_write AFTER UPDATE ON system_email DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_system_email()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, conn := setupStorage(t)
			admin := systemEmailAdmin(t, conn)
			original := systememail.Record{Server: systememail.Server{Host: "smtp.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
			require.NoError(t, db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(*systememail.Record) (systememail.Change, error) {
				return systememail.Change{Record: original, At: systemEmailSavedAt}, nil
			}))
			_, err := conn.Exec(t.Context(), `CREATE FUNCTION reject_system_email() RETURNS trigger LANGUAGE plpgsql AS
  $$ BEGIN RAISE EXCEPTION 'forced system email failure'; END $$`)
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), c.trigger)
			require.NoError(t, err)

			err = db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(current *systememail.Record) (systememail.Change, error) {
				next := *current
				next.Host = "mail.example.com"
				return systememail.Change{Record: next, At: systemEmailSavedAt}, nil
			})
			require.ErrorContains(t, err, "forced system email failure")

			got, err := db.ReadSystemEmail(t.Context())
			require.NoError(t, err)
			original.Revision = 1
			assert.Equal(t, &original, got, "a failed save is not a revision")
			assert.Equal(t, []auditEvent{savedBy(admin)}, auditEvents(t, conn))
		})
	}
}

// The table repeats the feature's consistency rules for writes that skip it.
func TestSystemEmailChecks(t *testing.T) {
	conn := migratedConn(t)
	const insert = `INSERT INTO system_email (host, port, security, username, password_key_id, password_ciphertext, from_address, from_name)
		VALUES ('smtp.example.com', $1, $2, $3, $4, $5, 'amplop@example.com', 'amplop')`
	user, empty, key, none := "amplop", "", "1", ""
	sealed := []byte("sealed")

	cases := []struct {
		name       string
		port       int
		security   string
		username   *string
		keyID      *string
		sealed     []byte
		constraint string
	}{
		{"port zero", 0, "none", nil, nil, nil, "system_email_port_check"},
		{"port too large", 65536, "none", nil, nil, nil, "system_email_port_check"},
		{"unknown security", 465, "ssl", nil, nil, nil, "system_email_security_check"},
		{"empty username", 587, "starttls", &empty, &key, sealed, "system_email_username_check"},
		{"empty key ID", 587, "starttls", &user, &none, sealed, "system_email_password_key_id_check"},
		{"empty ciphertext", 587, "starttls", &user, &key, []byte{}, "system_email_password_ciphertext_check"},
		{"key without ciphertext", 587, "starttls", &user, &key, nil, "system_email_password_sealed"},
		{"username without password", 587, "starttls", &user, nil, nil, "system_email_sign_in_paired"},
		{"password without username", 587, "starttls", nil, &key, sealed, "system_email_sign_in_paired"},
		{"username without TLS", 25, "none", &user, &key, sealed, "system_email_sign_in_encrypted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(t.Context(), insert, c.port, c.security, c.username, c.keyID, c.sealed)

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, checkViolation, pgErr.Code)
			assert.Equal(t, c.constraint, pgErr.ConstraintName)
		})
	}

	_, err := conn.Exec(t.Context(), insert, 587, "starttls", &user, &key, sealed)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), insert, 25, "none", nil, nil, nil)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr, "a second row is rejected")
	assert.Equal(t, uniqueViolation, pgErr.Code)
	_, err = conn.Exec(t.Context(), "INSERT INTO system_email (id, host, port, security, from_address, from_name) VALUES (false, 'localhost', 25, 'none', 'amplop@localhost', 'amplop')")
	require.ErrorAs(t, err, &pgErr, "only the true key is allowed")
	assert.Equal(t, checkViolation, pgErr.Code)
}

func TestSystemEmailMigrationDown(t *testing.T) {
	url := postgrestest.Migrated(t)
	err := postgres.DownTo(t.Context(), url, 12)
	require.NoError(t, err)
	err = postgres.Migrate(t.Context(), url, discard)
	require.NoError(t, err)
}

// The tested time is saved only for the revision that was tested; a save
// since then makes the update change nothing.
func TestSystemEmailUpdateTestedAt(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	original := systememail.Record{Server: systememail.Server{Host: "smtp.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
	save := func() {
		require.NoError(t, db.UpdateSystemEmail(t.Context(), memberid.From(admin), func(*systememail.Record) (systememail.Change, error) {
			return systememail.Change{Record: original, At: systemEmailSavedAt}, nil
		}))
	}
	tested := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	save()
	first, err := db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	require.NotNil(t, first)

	// The tested revision records its time and stays the same revision.
	require.NoError(t, db.UpdateSystemEmailTestedAt(t.Context(), first.Revision, &tested))
	got, err := db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NotNil(t, got.TestedAt)
	assert.True(t, tested.Equal(*got.TestedAt))
	assert.Equal(t, first.Revision, got.Revision)
	assert.Equal(t, []auditEvent{savedBy(admin)}, auditEvents(t, conn), "recording is not audited")

	// A save, even of the same values, is a new revision; the old one records nothing.
	save()
	require.NoError(t, db.UpdateSystemEmailTestedAt(t.Context(), first.Revision, &tested))
	got, err = db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, first.Revision+1, got.Revision)
	assert.Nil(t, got.TestedAt)
}

// With nothing saved, recording a tested time writes nothing.
func TestSystemEmailUpdateTestedAtNotConfigured(t *testing.T) {
	db, conn := setupStorage(t)
	tested := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

	err := db.UpdateSystemEmailTestedAt(t.Context(), 1, &tested)
	require.NoError(t, err)

	var rows int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM system_email").Scan(&rows))
	assert.Zero(t, rows)
}
