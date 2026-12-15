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
		member = memberFromRow(row)

		// 2. Let update decide. Keeping the member writes nothing.
		change, err := update(member.State)
		if err != nil {
			return err
		}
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

		// 3. Save the status. Return the saved time, which pgx truncates to
		// microseconds, so the result equals what a later read finds.
		saved, err := queries.UpdateUserDeactivatedAt(ctx, sqlc.UpdateUserDeactivatedAtParams{
			UserID: memberID.Int64(), DeactivatedAt: deactivatedAt,
		})
		if err != nil {
			return fmt.Errorf("save member status: %w", err)
		}
		row.DeactivatedAt = saved
		member = memberFromRow(row)
		if change.Action == members.ActionDeactivate {
			// 4. On deactivation, end every way in the member has. The
			// password and factor stay, so reactivating restores the account
			// as it was.
			if err := queries.DeleteUserSessions(ctx, memberID.Int64()); err != nil {
				return fmt.Errorf("end member sessions: %w", err)
			}
			if _, err := queries.DeleteUserSignInChallenges(ctx, memberID.Int64()); err != nil {
				return fmt.Errorf("remove member challenges: %w", err)
			}
			if err := queries.DeleteUserEmailVerificationLinks(ctx, memberID.Int64()); err != nil {
				return fmt.Errorf("remove member verification links: %w", err)
			}
			if _, err := queries.DeleteUserPasswordResetLinks(ctx, memberID.Int64()); err != nil {
				return fmt.Errorf("remove member reset links: %w", err)
			}
		}

		// 5. Record the event.
		actor, target := actorID.Int64(), memberID.Int64()
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, action, &actor, &target); err != nil {
			return fmt.Errorf("record member status: %w", err)
		}
		return nil
	})
	if err != nil {
		return members.Member{}, err
	}
	return member, nil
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
