package identitystore

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// ReadSystemEmail returns nil when no settings are saved.
func (db *DB) ReadSystemEmail(ctx context.Context) (*systememail.Record, error) {
	return readSystemEmail(ctx, sqlc.New(db.pool))
}

func readSystemEmail(ctx context.Context, queries *sqlc.Queries) (*systememail.Record, error) {
	row, err := queries.ReadSystemEmail(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read system email: %w", err)
	}

	return &systememail.Record{
		Server:       systemEmailServer(row.Host, row.Port, row.Security, row.Username),
		Password:     systemEmailPassword(row.PasswordKeyID, row.PasswordCiphertext),
		FromAddress:  row.FromAddress,
		FromName:     row.FromName,
		TestedAt:     row.TestedAt,
		Revision:     row.Revision,
		SavedAt:      row.SavedAt,
		SavedByEmail: row.SavedByEmail,
	}, nil
}

// systemEmailServer returns the server the settings' columns hold; a nil
// username means no sign-in.
func systemEmailServer(host string, port int32, security string, username *string) systememail.Server {
	server := systememail.Server{Host: host, Port: int(port), Security: systememail.Security(security)}
	if username != nil {
		server.Username = *username
	}
	return server
}

// systemEmailPassword returns the sealed password the settings' columns
// hold, the zero value when keyID is nil.
func systemEmailPassword(keyID *string, ciphertext []byte) encryption.Sealed {
	if keyID == nil {
		return encryption.Sealed{}
	}
	return encryption.SealedFrom(*keyID, ciphertext)
}

const systemEmailSavedAction = "system-email-saved"

// UpdateSystemEmail saves the settings update returns for the current ones,
// nil when none are saved, records actorID as the administrator who saved
// them at the change's time, and returns them as saved, in one transaction. A
// save that replaces settings also keeps a copy of them and saves the change
// notice there. It saves nothing and returns [systememail.ErrSessionEnded]
// when the actor's session with sessionID has ended.
func (db *DB) UpdateSystemEmail(ctx context.Context, actorID memberid.ID, sessionID uuid.UUID, update func(*systememail.Record) (systememail.Change, error)) (systememail.Record, error) {
	var saved systememail.Record
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the table, not the row: the keep-password decision reads the
		// stored row, so saves must not interleave, and the first save has no
		// row to lock.
		if err := queries.LockSystemEmail(ctx); err != nil {
			return fmt.Errorf("lock system email: %w", err)
		}

		// 2. Read that the request's session is still theirs: it was checked
		// before the request's body was read, and may have ended since. A recovery
		// that removes the settings ends every session of the account it recovers
		// under the lock above, so a save from that account that waited for one
		// does not put settings back. The session needs no lock: ending it beside
		// the save gives the same as ending it right after.
		_, err := queries.ReadUserSessionByID(ctx, sqlc.ReadUserSessionByIDParams{UserID: actorID.Int64(), ID: sessionID})
		if errors.Is(err, pgx.ErrNoRows) {
			return systememail.ErrSessionEnded
		}
		if err != nil {
			return fmt.Errorf("read saving session: %w", err)
		}

		// 3. Read the settings and let update decide.
		current, err := readSystemEmail(ctx, queries)
		if err != nil {
			return err
		}
		change, err := update(current)
		if err != nil {
			return err
		}
		next := change.Record

		// 4. Copy the settings in force before they are overwritten, for the
		// notice that goes out through them. A first save replaces none.
		var replacementID int64
		if current != nil {
			replacementID, err = queries.InsertSystemEmailReplacement(ctx)
			if err != nil {
				return fmt.Errorf("keep replaced system email: %w", err)
			}
		}

		params := sqlc.UpsertSystemEmailParams{
			Host:          next.Host,
			Port:          int32(next.Port), // systememail limits ports to 1 to 65535.
			Security:      string(next.Security),
			FromAddress:   next.FromAddress,
			FromName:      next.FromName,
			SavedAt:       change.At,
			SavedByUserID: actorID.Int64(),
		}
		if next.Username != "" {
			params.Username = &next.Username
		}
		if !next.Password.IsZero() {
			keyID := next.Password.KeyID()
			params.PasswordKeyID, params.PasswordCiphertext = &keyID, next.Password.Reveal()
		}
		if err := queries.UpsertSystemEmail(ctx, params); err != nil {
			return fmt.Errorf("save system email: %w", err)
		}

		// The event names only the actor: no account is affected, and setting
		// values are not recorded.
		actor := actorID.Int64()
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, systemEmailSavedAction, &actor, nil); err != nil {
			return fmt.Errorf("record system email save: %w", err)
		}

		// Save the notice in this transaction, so it commits or rolls back with
		// the save.
		if current != nil {
			if err := db.jobs.EnqueueSystemEmailChangeNotice(ctx, tx, replacementID, actorID, change.At); err != nil {
				return fmt.Errorf("save system email change notice: %w", err)
			}
		}

		// 5. Read the row last, so the answer shows what was saved.
		record, err := readSystemEmail(ctx, queries)
		if err != nil {
			return err
		}
		saved = *record
		return nil
	})
	if err != nil {
		return systememail.Record{}, err
	}
	return saved, nil
}

// UpdateSystemEmailTestedAt saves testedAt as the tested time if the settings
// still have revision; otherwise it changes nothing.
func (db *DB) UpdateSystemEmailTestedAt(ctx context.Context, revision int64, testedAt *time.Time) error {
	err := sqlc.New(db.pool).UpdateSystemEmailTestedAt(ctx, sqlc.UpdateSystemEmailTestedAtParams{TestedAt: testedAt, Revision: revision})
	if err != nil {
		return fmt.Errorf("record system email test: %w", err)
	}
	return nil
}

// ReserveTestMessage implements [systememail.Storage.ReserveTestMessage].
func (db *DB) ReserveTestMessage(ctx context.Context, actorID memberid.ID, sessionID uuid.UUID, now time.Time, check func(earlier []time.Time) (attemptlimit.Span, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// 1. Lock the attempts, the lock every test message shares.
		if err := attemptstore.LockLimit(ctx, tx, attemptstore.TestMessage); err != nil {
			return err
		}

		// 2. Read that the request's session is still theirs, as a save does: it
		// was checked before the request's body was read. A recovery that removes
		// the settings clears the count and ends every session of the account it
		// recovers under the lock above, so a test message from that account that
		// waited for one does not count after it. The session needs no lock: ending
		// it beside the count gives the same as ending it right after.
		_, err := sqlc.New(tx).ReadUserSessionByID(ctx, sqlc.ReadUserSessionByIDParams{UserID: actorID.Int64(), ID: sessionID})
		if errors.Is(err, pgx.ErrNoRows) {
			return systememail.ErrSessionEnded
		}
		if err != nil {
			return fmt.Errorf("read test message's session: %w", err)
		}

		// 3. List the counted messages, whoever sent them, and let check decide.
		counted, err := attemptstore.ListByLimit(ctx, tx, attemptstore.TestMessage, now)
		if err != nil {
			return err
		}
		earlier := make([]time.Time, 0, len(counted))
		for _, attempt := range counted {
			earlier = append(earlier, attempt.CreatedAt)
		}
		span, err := check(earlier)
		if err != nil {
			return err
		}

		subject := attemptstore.MemberSubject(actorID)
		_, err = attemptstore.Insert(ctx, tx, attemptstore.TestMessage, attemptstore.Attempt{Subject: &subject, Span: span})
		return err
	})
}

// ReadSystemEmailChangeNotice returns what the change notice of the
// replacement with replacementID needs for the user with recipientID, when
// the user with actorID saved the change.
func (db *DB) ReadSystemEmailChangeNotice(ctx context.Context, replacementID int64, actorID, recipientID memberid.ID) (systememail.ChangeNoticeState, error) {
	row, err := sqlc.New(db.pool).ReadSystemEmailChangeNotice(ctx, sqlc.ReadSystemEmailChangeNoticeParams{ID: replacementID, ActorID: actorID.Int64(), RecipientID: recipientID.Int64()})
	if err != nil {
		return systememail.ChangeNoticeState{}, fmt.Errorf("read system email change notice: %w", err)
	}
	state := systememail.ChangeNoticeState{
		Replaced: systememail.Record{
			Server:      systemEmailServer(row.Host, row.Port, row.Security, row.Username),
			Password:    systemEmailPassword(row.PasswordKeyID, row.PasswordCiphertext),
			FromAddress: row.FromAddress,
			FromName:    row.FromName,
		},
		ActorEmail: row.ActorEmail,
	}
	if row.RecipientEmail != nil {
		state.RecipientEmail = *row.RecipientEmail
	}
	return state, nil
}

// ListSystemEmailReplacementPasswords returns the password of every kept
// replacement that has one, oldest first.
func (db *DB) ListSystemEmailReplacementPasswords(ctx context.Context) ([]systememail.ReplacedPassword, error) {
	rows, err := sqlc.New(db.pool).ListSystemEmailReplacementPasswords(ctx)
	if err != nil {
		return nil, fmt.Errorf("list replaced system email passwords: %w", err)
	}
	passwords := make([]systememail.ReplacedPassword, 0, len(rows))
	for _, row := range rows {
		passwords = append(passwords, systememail.ReplacedPassword{
			Server:   systemEmailServer(row.Host, row.Port, row.Security, row.Username),
			Password: systemEmailPassword(row.PasswordKeyID, row.PasswordCiphertext),
		})
	}
	return passwords, nil
}

// DeleteSystemEmailReplacement deletes the replacement with replacementID;
// deleting one already gone changes nothing.
func (db *DB) DeleteSystemEmailReplacement(ctx context.Context, replacementID int64) error {
	if err := sqlc.New(db.pool).DeleteSystemEmailReplacement(ctx, replacementID); err != nil {
		return fmt.Errorf("delete replaced system email: %w", err)
	}
	return nil
}
