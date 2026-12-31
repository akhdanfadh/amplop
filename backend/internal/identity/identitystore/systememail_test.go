package identitystore

import (
	"context"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// uniqueViolation is PostgreSQL's error code for a duplicate key.
const uniqueViolation = "23505"

// systemEmailAdminEmail is the address of the administrator who saves settings
// in a test.
const systemEmailAdminEmail = "admin@example.com"

// systemEmailAdmin adds an administrator with email, who saves settings in a
// test.
func systemEmailAdmin(t *testing.T, conn *pgx.Conn, email string) int64 {
	t.Helper()

	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'unused', 'admin', now()) RETURNING id", email).Scan(&id))
	return id
}

// adminSession saves a session of the administrator with id, as a sign-in does,
// and returns its ID, which a save checks.
func adminSession(t *testing.T, db *DB, id memberid.ID) uuid.UUID {
	t.Helper()
	state := sessionOf(fmt.Sprintf("administrator %d's", id.Int64()))
	insertSession(t, db.pool, id, state)
	identity, err := db.ReadSessionIdentity(t.Context(), state.TokenHash)
	require.NoError(t, err)
	return identity.Session.ID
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

// Two first saves have no row to lock; the table lock still makes the second
// wait and then see the first one's record.
func TestSystemEmailUpdateSerializes(t *testing.T) {
	db, conn := setupStorage(t)
	db = withJobs(t, db, conn)
	admin := systemEmailAdmin(t, conn, systemEmailAdminEmail)
	sessionID := adminSession(t, db, memberid.From(admin))
	first := systememail.Record{Server: systememail.Server{Host: "first.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
	var seen *systememail.Record

	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		_, err := db.UpdateSystemEmail(t.Context(), memberid.From(admin), sessionID, func(*systememail.Record) (systememail.Change, error) {
			return systememail.Change{Record: first, At: systemEmailSavedAt}, pause()
		})
		return err
	})
	var read *systememail.Record
	err := postgrestest.NotBlocked(t, conn, func() (err error) {
		read, err = db.ReadSystemEmail(t.Context())
		return err
	}, "reads stay available while a save holds the lock")
	require.NoError(t, err, "reads stay available while a save holds the lock")
	assert.Nil(t, read)
	secondDone := postgrestest.Blocked(t, conn, func() error {
		_, err := db.UpdateSystemEmail(t.Context(), memberid.From(admin), sessionID, func(current *systememail.Record) (systememail.Change, error) {
			seen = current
			return systememail.Change{Record: first, At: systemEmailSavedAt}, nil
		})
		return err
	}, "second save did not wait on the table lock")
	firstErr := finish()

	require.NoError(t, firstErr)
	require.NoError(t, <-secondDone)
	first.Revision, first.SavedAt, first.SavedByEmail = 1, systemEmailSavedAt, systemEmailAdminEmail
	assert.Equal(t, &first, seen)
	assert.Equal(t, []auditEvent{savedBy(admin), savedBy(admin)}, auditEvents(t, conn))
}

// The settings, their audit event, the copy of the settings they replace, and
// the job that tells of the change commit together: when any of the writes or
// the commit fails, the earlier settings stay and nothing new is kept.
func TestSystemEmailSaveFailure(t *testing.T) {
	for _, c := range []struct{ name, trigger string }{
		{"audit", "CREATE TRIGGER reject_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION reject_system_email()"},
		{"copy", "CREATE TRIGGER reject_write BEFORE INSERT ON system_email_replacements FOR EACH ROW EXECUTE FUNCTION reject_system_email()"},
		{"job", "CREATE TRIGGER reject_write BEFORE INSERT ON dbos.workflow_status FOR EACH ROW EXECUTE FUNCTION reject_system_email()"},
		{"commit", "CREATE CONSTRAINT TRIGGER reject_write AFTER UPDATE ON system_email DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_system_email()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, conn := setupStorage(t)
			db = withJobs(t, db, conn)
			admin := systemEmailAdmin(t, conn, systemEmailAdminEmail)
			sessionID := adminSession(t, db, memberid.From(admin))
			original := systememail.Record{Server: systememail.Server{Host: "smtp.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
			saved, err := db.UpdateSystemEmail(t.Context(), memberid.From(admin), sessionID, func(*systememail.Record) (systememail.Change, error) {
				return systememail.Change{Record: original, At: systemEmailSavedAt}, nil
			})
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), `CREATE FUNCTION reject_system_email() RETURNS trigger LANGUAGE plpgsql AS
  $$ BEGIN RAISE EXCEPTION 'forced system email failure'; END $$`)
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), c.trigger)
			require.NoError(t, err)

			_, err = db.UpdateSystemEmail(t.Context(), memberid.From(admin), sessionID, func(current *systememail.Record) (systememail.Change, error) {
				next := *current
				next.Host = "mail.example.com"
				return systememail.Change{Record: next, At: systemEmailSavedAt}, nil
			})
			require.ErrorContains(t, err, "forced system email failure")

			got, err := db.ReadSystemEmail(t.Context())
			require.NoError(t, err)
			assert.Equal(t, &saved, got, "a failed save is not a revision")
			assert.Equal(t, []auditEvent{savedBy(admin)}, auditEvents(t, conn))
			assert.Zero(t, rowCount(t, conn, "SELECT count(*) FROM system_email_replacements"))
			assert.Zero(t, rowCount(t, conn, "SELECT count(*) FROM dbos.workflow_status WHERE name = 'amplop.system-email-change-notice'"))
		})
	}
}

// cancellingJobs saves the change notice like the [Jobs] it wraps, then
// cancels the save's context, so whatever the save asks next fails.
type cancellingJobs struct {
	Jobs
	cancel context.CancelFunc
}

func (j cancellingJobs) EnqueueSystemEmailChangeNotice(ctx context.Context, tx pgx.Tx, replacementID int64, actorID memberid.ID, savedAt time.Time) error {
	defer j.cancel()
	return j.Jobs.EnqueueSystemEmailChangeNotice(ctx, tx, replacementID, actorID, savedAt)
}

// A save whose answer cannot be read saves nothing: an administrator told of
// a failure can save again.
func TestSystemEmailAnswerUnread(t *testing.T) {
	// Given saved settings, and a save whose context ends once its job is
	// saved, right before it reads its answer.
	db, conn := setupStorage(t)
	db = withJobs(t, db, conn)
	admin := systemEmailAdmin(t, conn, systemEmailAdminEmail)
	sessionID := adminSession(t, db, memberid.From(admin))
	original := systememail.Record{Server: systememail.Server{Host: "smtp.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
	saved, err := db.UpdateSystemEmail(t.Context(), memberid.From(admin), sessionID, func(*systememail.Record) (systememail.Change, error) {
		return systememail.Change{Record: original, At: systemEmailSavedAt}, nil
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelling := New(db.pool, cancellingJobs{Jobs: db.jobs, cancel: cancel})

	// When
	_, err = cancelling.UpdateSystemEmail(ctx, memberid.From(admin), sessionID, func(current *systememail.Record) (systememail.Change, error) {
		next := *current
		next.Host = "mail.example.com"
		return systememail.Change{Record: next, At: systemEmailSavedAt}, nil
	})

	// Then
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "read system email: ")
	got, err := db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	assert.Equal(t, &saved, got)
	assert.Equal(t, []auditEvent{savedBy(admin)}, auditEvents(t, conn))
	assert.Zero(t, rowCount(t, conn, "SELECT count(*) FROM system_email_replacements"))
	assert.Zero(t, rowCount(t, conn, "SELECT count(*) FROM dbos.workflow_status WHERE name = 'amplop.system-email-change-notice'"))
}

// The settings name the administrator who saved them last, and when, and a
// save answers what a read then does.
func TestSystemEmailSavedByLast(t *testing.T) {
	// Given settings one administrator saved.
	db, conn := setupStorage(t)
	db = withJobs(t, db, conn)
	settings := systememail.Record{Server: systememail.Server{Host: "smtp.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "amplop@example.com", FromName: "amplop"}
	save := func(email string, at time.Time) systememail.Record {
		admin := memberid.From(systemEmailAdmin(t, conn, email))
		saved, err := db.UpdateSystemEmail(t.Context(), admin, adminSession(t, db, admin), func(*systememail.Record) (systememail.Change, error) {
			return systememail.Change{Record: settings, At: at}, nil
		})
		require.NoError(t, err)
		return saved
	}
	save(systemEmailAdminEmail, systemEmailSavedAt)

	// When another one saves them later.
	later := systemEmailSavedAt.Add(time.Hour)
	saved := save("other@example.com", later)

	// Then
	settings.Revision, settings.SavedAt, settings.SavedByEmail = 2, later, "other@example.com"
	assert.Equal(t, settings, saved)
	read, err := db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	assert.Equal(t, &settings, read)
}

// A test message whose session cannot be read is not counted.
func TestReserveTestMessageSessionUnread(t *testing.T) {
	// Given a database whose sessions cannot be read.
	db, conn := setupStorage(t)
	admin := memberid.From(systemEmailAdmin(t, conn, systemEmailAdminEmail))
	sessionID := adminSession(t, db, admin)
	_, err := conn.Exec(t.Context(), "ALTER TABLE transient.sessions RENAME TO sessions_gone")
	require.NoError(t, err)

	// When a test message is counted.
	err = db.ReserveTestMessage(t.Context(), admin, sessionID, fixtureTime, func([]time.Time) (attemptlimit.Span, error) {
		t.Error("the count went on")
		return testMessageSpan, nil
	})

	// Then the error names what could not be read.
	require.ErrorContains(t, err, "read test message's session: ")
	assert.Zero(t, rowCount(t, conn, countTestMessages))
}

// A save that cannot read the session it was asked with saves nothing.
func TestSystemEmailSessionUnread(t *testing.T) {
	// Given a database whose sessions cannot be read.
	db, conn := setupStorage(t)
	admin := memberid.From(systemEmailAdmin(t, conn, systemEmailAdminEmail))
	sessionID := adminSession(t, db, admin)
	_, err := conn.Exec(t.Context(), "ALTER TABLE transient.sessions RENAME TO sessions_gone")
	require.NoError(t, err)

	// When settings are saved.
	_, err = db.UpdateSystemEmail(t.Context(), admin, sessionID, func(*systememail.Record) (systememail.Change, error) {
		t.Error("the save went on")
		return systememail.Change{}, nil
	})

	// Then the save names what it could not read.
	require.ErrorContains(t, err, "read saving session: ")
	saved, err := db.ReadSystemEmail(t.Context())
	require.NoError(t, err)
	assert.Nil(t, saved)
}

// A save keeps every setting of the row it replaces. A column added to
// system_email fails here until the save copies it, or this test names it
// beside those that say nothing about how to send.
func TestSystemEmailReplacementComplete(t *testing.T) {
	// Given saved settings with every column filled.
	db, conn := setupStorage(t)
	db = withJobs(t, db, conn)
	admin := memberid.From(systemEmailAdmin(t, conn, systemEmailAdminEmail))
	sessionID := adminSession(t, db, admin)
	save := func(record systememail.Record) {
		_, err := db.UpdateSystemEmail(t.Context(), admin, sessionID, func(*systememail.Record) (systememail.Change, error) {
			return systememail.Change{Record: record, At: systemEmailSavedAt}, nil
		})
		require.NoError(t, err)
	}
	save(systememail.Record{
		Server:      systememail.Server{Host: "smtp.example.com", Port: 587, Security: systememail.SecuritySTARTTLS, Username: "amplop"},
		Password:    encryption.SealedFrom("1", []byte("sealed")),
		FromAddress: "amplop@example.com",
		FromName:    "amplop",
	})
	settingsIn := func(query string) (settings map[string]any) {
		require.NoError(t, conn.QueryRow(t.Context(), query).Scan(&settings))
		return settings
	}
	saved := settingsIn("SELECT to_jsonb(s) - '{id,tested_at,revision,saved_at,saved_by_user_id}'::text[] FROM system_email s")
	for column, value := range saved {
		require.NotEmpty(t, value, "fill the column %s, or its copy proves nothing", column)
	}

	// When others replace them.
	save(systememail.Record{Server: systememail.Server{Host: "mail.example.com", Port: 25, Security: systememail.SecurityNone}, FromAddress: "mail@example.com", FromName: "Mail"})

	// Then the copy holds them all.
	assert.Equal(t, saved, settingsIn("SELECT to_jsonb(r) - 'id' FROM system_email_replacements r"))
}

// The table repeats the feature's consistency rules for writes that skip it.
func TestSystemEmailChecks(t *testing.T) {
	conn := migratedConn(t)
	admin := systemEmailAdmin(t, conn, systemEmailAdminEmail)
	const insert = `INSERT INTO system_email (host, port, security, username, password_key_id, password_ciphertext, from_address, from_name, saved_at, saved_by_user_id)
		VALUES ('smtp.example.com', $1, $2, $3, $4, $5, 'amplop@example.com', 'amplop', now(), $6)`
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
			_, err := conn.Exec(t.Context(), insert, c.port, c.security, c.username, c.keyID, c.sealed, admin)

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, checkViolation, pgErr.Code)
			assert.Equal(t, c.constraint, pgErr.ConstraintName)
		})
	}

	_, err := conn.Exec(t.Context(), insert, 587, "starttls", &user, &key, sealed, admin)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), insert, 25, "none", nil, nil, nil, admin)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr, "a second row is rejected")
	assert.Equal(t, uniqueViolation, pgErr.Code)
	_, err = conn.Exec(t.Context(), "INSERT INTO system_email (id, host, port, security, from_address, from_name, saved_at, saved_by_user_id) VALUES (false, 'localhost', 25, 'none', 'amplop@localhost', 'amplop', now(), $1)", admin)
	require.ErrorAs(t, err, &pgErr, "only the true key is allowed")
	assert.Equal(t, checkViolation, pgErr.Code)
}
