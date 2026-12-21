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

// errNoLink means storage was asked to complete a registration or a
// password reset without a link.
var errNoLink = errors.New("link not found")

// ReadRegistration returns the saved state and the system email settings
// in use.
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
	return registration.Record{State: registrationState(open), SystemEmail: settings}, nil
}

// UpdateRegistration saves the state update returns for the current
// registration state and system email settings, and records
// actorID as the administrator who set it, in one transaction. Closing also
// deletes every registration attempt and link. A zero change saves and
// records nothing.
func (db *DB) UpdateRegistration(ctx context.Context, actorID memberid.ID, update func(registration.Record) (registration.StateChange, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Take the lock every registration request shares, first, as the
		// lock order has it. A close deletes what requests save, so it must
		// wait for those in progress; an open takes it too, since the action
		// is known only once the state is read.
		if err := queries.LockRegistrationAttempts(ctx); err != nil {
			return fmt.Errorf("lock registration attempts: %w", err)
		}

		// 2. Lock registration and read the system email settings. The
		// settings are not locked: a save or a test landing meanwhile gives
		// what the two give a moment apart.
		open, err := queries.LockRegistration(ctx)
		if err != nil {
			return fmt.Errorf("lock registration: %w", err)
		}
		settings, err := readSystemEmail(ctx, queries)
		if err != nil {
			return err
		}

		// 3. Let update decide.
		change, err := update(registration.Record{State: registrationState(open), SystemEmail: settings})
		if err != nil {
			return err
		}
		if change.State == "" {
			return nil
		}

		// 4. Save the state.
		open = change.State == registration.StateOpen
		if err := queries.UpdateRegistration(ctx, open); err != nil {
			return fmt.Errorf("save registration: %w", err)
		}

		// 5. Record the event. It names only the actor: no account is
		// affected.
		action := registrationClosedAction
		if open {
			action = registrationOpenedAction
		}
		actor := actorID.Int64()
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, action, &actor, nil); err != nil {
			return fmt.Errorf("record registration save: %w", err)
		}
		if open {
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
}

// registrationState returns the State the registration.open column stores.
func registrationState(open bool) registration.State {
	if open {
		return registration.StateOpen
	}
	return registration.StateClosed
}

// RequestRegistration saves the attempt and the link create returns for a
// request for email, in one transaction, given the registration state,
// whether email has an account, and the attempts made after since.
func (db *DB) RequestRegistration(ctx context.Context, email string, since time.Time, create func(registration.RequestState) (registration.RequestChange, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the attempts, the lock every registration request shares.
		if err := queries.LockRegistrationAttempts(ctx); err != nil {
			return fmt.Errorf("lock registration attempts: %w", err)
		}

		// 2. Delete attempts created at or before since.
		if err := queries.DeleteOldRegistrationAttempts(ctx, since); err != nil {
			return fmt.Errorf("delete old registration attempts: %w", err)
		}

		// 3. Read the state, the email's account, and the attempts. The state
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
		rows, err := queries.ListRegistrationAttempts(ctx)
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

		// 4. Let create decide.
		change, err := create(registration.RequestState{
			Registration:  record,
			AccountExists: exists,
			Attempts:      attempts,
		})
		if err != nil {
			return err
		}

		// 5. Save the attempt, and the link if create made one.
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

// ReadCompletion returns the registration state, the link with hash, and
// whether an account has the link's email, without a lock.
func (db *DB) ReadCompletion(ctx context.Context, hash [sha256.Size]byte) (registration.CompleteState, error) {
	queries := sqlc.New(db.pool)
	open, err := queries.ReadRegistration(ctx)
	if err != nil {
		return registration.CompleteState{}, fmt.Errorf("read registration: %w", err)
	}

	state := registration.CompleteState{Registration: registration.Record{State: registrationState(open)}}
	row, err := queries.ReadRegistrationLink(ctx, hash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return registration.CompleteState{}, fmt.Errorf("read registration link: %w", err)
	}
	state.Link = &registration.Link{TokenHash: hash, Email: row.Email, CreatedAt: row.CreatedAt.UTC(), ExpiresAt: row.ExpiresAt.UTC()}
	state.AccountExists, err = queries.HasUserEmail(ctx, row.Email)
	if err != nil {
		return registration.CompleteState{}, fmt.Errorf("read user email: %w", err)
	}
	return state, nil
}

// CompleteRegistration creates a member from the link with hash, in one
// transaction, if create accepts what it reads for the link and email, and
// returns the member.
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
		state := registration.CompleteState{Registration: registration.Record{State: registrationState(open)}}
		state.AccountExists, err = queries.HasUserEmail(ctx, email)
		if err != nil {
			return fmt.Errorf("read user email: %w", err)
		}
		row, err := queries.ReadRegistrationLink(ctx, hash[:])
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read registration link: %w", err)
		}
		if err == nil {
			state.Link = &registration.Link{TokenHash: hash, Email: row.Email, CreatedAt: row.CreatedAt.UTC(), ExpiresAt: row.ExpiresAt.UTC()}
		}

		// 3. Let create accept or refuse.
		change, err := create(state)
		if err != nil {
			return err
		}
		// create must refuse a missing link; this guards other callers.
		if state.Link == nil {
			return errNoLink
		}

		// 4. Insert the member. The link decides the email, whatever the
		// caller passed.
		inserted, err := queries.InsertMemberUser(ctx, sqlc.InsertMemberUserParams{
			Email: state.Link.Email, PasswordHash: change.PasswordHash.Reveal(), EmailVerifiedAt: &change.At, CreatedAt: change.At,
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

// DeleteExpiredRegistrationLinks deletes up to limit links expiring at or
// before expiredBy, skipping links another transaction holds, and returns
// how many it deleted.
func (db *DB) DeleteExpiredRegistrationLinks(ctx context.Context, expiredBy time.Time, limit int) (int, error) {
	deleted, err := sqlc.New(db.pool).DeleteExpiredRegistrationLinkBatch(ctx, sqlc.DeleteExpiredRegistrationLinkBatchParams{
		ExpiredBy: expiredBy, BatchSize: int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired registration links: %w", err)
	}
	return int(deleted), nil
}
