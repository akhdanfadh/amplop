package identitystore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/members"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

const (
	memberDeactivatedAction = "member-deactivated"
	memberReactivatedAction = "member-reactivated"
)

// ReadMembers implements [members.Storage.ReadMembers].
func (db *DB) ReadMembers(ctx context.Context) ([]members.Member, error) {
	rows, err := sqlc.New(db.pool).ReadMemberUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("read members: %w", err)
	}
	listed := make([]members.Member, len(rows))
	for i, row := range rows {
		// Both queries select the same columns, so one mapping serves them.
		listed[i] = memberFromRow(sqlc.LockMemberUserRow(row))
	}
	return listed, nil
}

// UpdateMember implements [members.Storage.UpdateMember].
func (db *DB) UpdateMember(ctx context.Context, actorID, memberID memberid.ID, update func(members.State) (members.Change, error)) (members.Member, error) {
	var member members.Member
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member.
		row, err := queries.LockMemberUser(ctx, memberID.Int64())
		if errors.Is(err, pgx.ErrNoRows) {
			return account.ErrUserNotFound
		}
		if err != nil {
			return fmt.Errorf("lock member: %w", err)
		}

		// 2. Let update decide, and save its change.
		change, err := update(memberFromRow(row).State)
		if err != nil {
			return err
		}
		if err := saveMemberChange(ctx, tx, actorID, memberID, change); err != nil {
			return err
		}

		// 3. Return the time as saved, which pgx cuts to whole microseconds,
		// so the result equals what a later read finds.
		switch change.Action {
		case members.ActionKeep:
		case members.ActionDeactivate:
			saved := change.At.Truncate(time.Microsecond)
			row.DeactivatedAt = &saved
		case members.ActionReactivate:
			row.DeactivatedAt = nil
		}
		member = memberFromRow(row)
		return nil
	})
	if err != nil {
		return members.Member{}, err
	}
	return member, nil
}

// saveMemberChange saves change, made by the administrator with actorID to
// the member with memberID, through tx, which holds the member's lock.
// [members.ActionKeep] saves nothing.
func saveMemberChange(ctx context.Context, tx pgx.Tx, actorID, memberID memberid.ID, change members.Change) error {
	queries := sqlc.New(tx)

	var action string
	var deactivatedAt *time.Time
	switch change.Action {
	case members.ActionKeep:
		return nil
	case members.ActionDeactivate:
		action, deactivatedAt = memberDeactivatedAction, &change.At
	case members.ActionReactivate:
		action = memberReactivatedAction
	default:
		return fmt.Errorf("unknown member action %d", change.Action)
	}

	// 1. Save the status.
	if _, err := queries.UpdateUserDeactivatedAt(ctx, sqlc.UpdateUserDeactivatedAtParams{UserID: memberID.Int64(), DeactivatedAt: deactivatedAt}); err != nil {
		return fmt.Errorf("save member status: %w", err)
	}

	// 2. On deactivation, end the sessions, unfinished sign-ins, and emailed
	// links, which would all work again after a reactivation. The password
	// and factor stay, so a reactivation restores the account as it was, and
	// so do the counts of failed sign-ins and codes: deactivating replaces
	// no password, so it gives a guesser no new tries.
	if change.Action == members.ActionDeactivate {
		if err := endSessions(ctx, queries, memberID); err != nil {
			return fmt.Errorf("end member sign-ins: %w", err)
		}
		if err := queries.DeleteUserEmailVerificationLinks(ctx, memberID.Int64()); err != nil {
			return fmt.Errorf("remove member verification links: %w", err)
		}
		if _, err := queries.DeleteUserPasswordResetLinks(ctx, memberID.Int64()); err != nil {
			return fmt.Errorf("remove member reset links: %w", err)
		}
	}

	// 3. Record the event.
	actor, target := actorID.Int64(), memberID.Int64()
	if err := postgres.InsertAuditEvent(ctx, tx, change.At, action, &actor, &target); err != nil {
		return fmt.Errorf("record member status: %w", err)
	}
	return nil
}

// memberFromRow returns the member a row describes, with times in UTC.
func memberFromRow(row sqlc.LockMemberUserRow) members.Member {
	member := members.Member{
		State:         members.State{User: account.User{ID: memberid.From(row.ID), Email: row.Email, Role: account.Role(row.Role)}},
		JoinedAt:      row.CreatedAt.UTC(),
		EmailVerified: row.EmailVerified,
		TOTPEnabled:   row.TotpEnabled,
	}
	if row.DeactivatedAt != nil {
		at := row.DeactivatedAt.UTC()
		member.DeactivatedAt = &at
	}
	return member
}
