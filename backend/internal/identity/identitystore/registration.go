package identitystore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/registration"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

const (
	registrationOpenedAction = "registration-opened"
	registrationClosedAction = "registration-closed"
	memberRegisteredAction   = "member-registered"
)

// ReadRegistration implements [registration.Storage.ReadRegistration].
func (db *DB) ReadRegistration(ctx context.Context) (registration.Record, error) {
	return readRegistration(ctx, sqlc.New(db.pool))
}

// readRegistration returns the saved state and the system email settings,
// each by its owner's query on queries.
func readRegistration(ctx context.Context, queries *sqlc.Queries) (registration.Record, error) {
	open, err := queries.ReadRegistration(ctx)
	if err != nil {
		return registration.Record{}, fmt.Errorf("read registration: %w", err)
	}
	settings, err := readSystemEmail(ctx, queries)
	if err != nil {
		return registration.Record{}, err
	}
	return registration.Record{Open: open, SystemEmail: settings}, nil
}

// UpdateRegistration implements [registration.Storage.UpdateRegistration].
func (db *DB) UpdateRegistration(ctx context.Context, actorID memberid.ID, update func(registration.Record) (registration.Change, error)) (registration.Record, error) {
	var saved registration.Record
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Take the lock every registration request shares, first, as the
		// lock order has it. A close deletes what requests save, so it must
		// wait for those in progress; an open takes it too, since the action
		// is known only once the state is read.
		if err := queries.LockRegistrationAttempts(ctx); err != nil {
			return fmt.Errorf("lock registration attempts: %w", err)
		}

		// 2. Read the state and the system email settings. Step 1's lock
		// makes saves take turns, and only a save writes the state; the
		// UPDATE below still makes a completion and a close wait for each
		// other. The settings are not locked: a system email save or test
		// that commits meanwhile gives the result it would give just before
		// or just after this one, and the status is judged again on every
		// read.
		var err error
		saved, err = readRegistration(ctx, queries)
		if err != nil {
			return err
		}

		// 3. Let update decide.
		change, err := update(saved)
		if err != nil {
			return err
		}
		var action string
		switch change.Action {
		case registration.ActionKeep:
			return nil
		case registration.ActionOpen:
			saved.Open, action = true, registrationOpenedAction
		case registration.ActionClose:
			saved.Open, action = false, registrationClosedAction
		default:
			return fmt.Errorf("unknown registration action %q", change.Action)
		}

		// 4. Save the state.
		if err := queries.UpdateRegistration(ctx, saved.Open); err != nil {
			return fmt.Errorf("save registration: %w", err)
		}

		// 5. Record the event. It names only the actor: no account is
		// affected.
		actor := actorID.Int64()
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, action, &actor, nil); err != nil {
			return fmt.Errorf("record registration save: %w", err)
		}
		if change.Action != registration.ActionClose {
			return nil
		}

		// 6. On a close, delete every attempt and link. Step 1's lock means
		// no request in progress saves one after this.
		if err := queries.DeleteAllRegistrationAttempts(ctx); err != nil {
			return fmt.Errorf("delete registration attempts: %w", err)
		}
		if err := queries.DeleteAllRegistrationLinks(ctx); err != nil {
			return fmt.Errorf("delete registration links: %w", err)
		}
		return nil
	})
	if err != nil {
		return registration.Record{}, err
	}
	return saved, nil
}

// RequestRegistration implements [registration.Storage.RequestRegistration].
func (db *DB) RequestRegistration(ctx context.Context, email string, since time.Time, create func(registration.RequestState) (registration.RequestChange, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the attempts, the lock every registration request shares.
		if err := queries.LockRegistrationAttempts(ctx); err != nil {
			return fmt.Errorf("lock registration attempts: %w", err)
		}

		// 2. Read the state, the email's account, and the attempts. The state
		// is not locked: a request only sends mail, and completing
		// registration checks the state again under its own lock.
		record, err := readRegistration(ctx, queries)
		if err != nil {
			return err
		}
		exists, err := queries.HasUserEmail(ctx, email)
		if err != nil {
			return fmt.Errorf("read user email: %w", err)
		}
		rows, err := queries.ListRegistrationAttempts(ctx, since)
		if err != nil {
			return fmt.Errorf("read registration attempts: %w", err)
		}
		var attempts []registration.Attempt
		for _, row := range rows {
			attempts = append(attempts, registration.Attempt{
				Email:        row.Email,
				ClientPrefix: row.ClientPrefix,
				Outcome:      registration.Outcome(row.Outcome),
				CreatedAt:    row.CreatedAt.UTC(),
			})
		}

		// 3. Let create decide.
		change, err := create(registration.RequestState{
			Registration:  record,
			AccountExists: exists,
			Attempts:      attempts,
		})
		if err != nil {
			return err
		}

		// 4. Save the attempt, and the link if create made one.
		attempt := change.Attempt
		if err := queries.InsertRegistrationAttempt(ctx, sqlc.InsertRegistrationAttemptParams{
			Email: attempt.Email, ClientPrefix: attempt.ClientPrefix, Outcome: string(attempt.Outcome), CreatedAt: attempt.CreatedAt,
		}); err != nil {
			return fmt.Errorf("insert registration attempt: %w", err)
		}
		if change.Link == nil {
			return nil
		}
		link := change.Link
		if err := queries.InsertRegistrationLink(ctx, sqlc.InsertRegistrationLinkParams{
			TokenHash: link.TokenHash[:], Email: link.Email, CreatedAt: link.CreatedAt, ExpiresAt: link.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("insert registration link: %w", err)
		}
		return nil
	})
}

// ReadCompletion implements [registration.Storage.ReadCompletion].
func (db *DB) ReadCompletion(ctx context.Context, hash [sha256.Size]byte, email string) (registration.CompleteState, error) {
	queries := sqlc.New(db.pool)
	open, err := queries.ReadRegistration(ctx)
	if err != nil {
		return registration.CompleteState{}, fmt.Errorf("read registration: %w", err)
	}
	return readCompletion(ctx, queries, open, hash, email)
}

// readCompletion returns the [registration.CompleteState] for open, the
// link with hash, and email, read through queries. Without a link it
// leaves [registration.CompleteState.AccountExists] false.
func readCompletion(ctx context.Context, queries *sqlc.Queries, open bool, hash [sha256.Size]byte, email string) (registration.CompleteState, error) {
	state := registration.CompleteState{Open: open}
	row, err := queries.ReadRegistrationLink(ctx, hash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return registration.CompleteState{}, fmt.Errorf("read registration link: %w", err)
	}
	state.Link = &registration.Link{TokenHash: hash, Email: row.Email, CreatedAt: row.CreatedAt.UTC(), ExpiresAt: row.ExpiresAt.UTC()}
	// Asked only once a link matches: only someone holding a link learns
	// whether an email has an account.
	state.AccountExists, err = queries.HasUserEmail(ctx, email)
	if err != nil {
		return registration.CompleteState{}, fmt.Errorf("read user email: %w", err)
	}
	return state, nil
}

// CompleteRegistration implements [registration.Storage.CompleteRegistration].
func (db *DB) CompleteRegistration(ctx context.Context, hash [sha256.Size]byte, email string, create func(registration.CompleteState) (registration.CompleteChange, error)) (account.User, error) {
	var user account.User
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock registration. Completions and closes wait for each other
		// here, so each sees the other's result.
		open, err := queries.LockRegistration(ctx)
		if err != nil {
			return fmt.Errorf("lock registration: %w", err)
		}

		// 2. Read the email's account and the link without locking either.
		// A close, which deletes links, and every other completion, which
		// adds a member, wait at step 1, so neither can change what this
		// reads.
		state, err := readCompletion(ctx, queries, open, hash, email)
		if err != nil {
			return err
		}

		// 3. Let create accept or refuse.
		change, err := create(state)
		if err != nil {
			return err
		}

		// 4. Insert the member with the email create accepted.
		inserted, err := queries.InsertMemberUser(ctx, sqlc.InsertMemberUserParams{
			Email: email, PasswordHash: change.PasswordHash.Reveal(), EmailVerifiedAt: &change.At, CreatedAt: change.At,
		})
		if err != nil {
			return fmt.Errorf("insert member user: %w", err)
		}

		// 5. Record the event. No session is needed to complete: whoever
		// holds the link acts, so the event names no actor.
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, memberRegisteredAction, nil, &inserted.ID); err != nil {
			return fmt.Errorf("record member registration: %w", err)
		}
		user = account.User{ID: memberid.From(inserted.ID), Email: inserted.Email, Role: account.Role(inserted.Role)}
		return nil
	})
	if err != nil {
		return account.User{}, err
	}
	return user, nil
}

// DeleteExpiredRegistrationLinks implements [registration.Storage.DeleteExpiredRegistrationLinks].
func (db *DB) DeleteExpiredRegistrationLinks(ctx context.Context, expiredBy time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredRegistrationLinkBatch(ctx, sqlc.DeleteExpiredRegistrationLinkBatchParams{
		ExpiredBy: expiredBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired registration links: %w", err)
	}
	return int(deleted), nil
}

// DeleteOldRegistrationAttempts implements [registration.Storage.DeleteOldRegistrationAttempts].
func (db *DB) DeleteOldRegistrationAttempts(ctx context.Context, since time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteOldRegistrationAttemptBatch(ctx, sqlc.DeleteOldRegistrationAttemptBatchParams{
		Since: since, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete old registration attempts: %w", err)
	}
	return int(deleted), nil
}
