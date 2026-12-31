// Package attemptstore saves the attempts that limits count in the table
// attempts, and lists those that still count.
//
// DESIGN: it holds what every limit does alike, and no limit's rule: which
// keys a limit counts by, how many attempts it takes, and what a refusal
// answers stay in its feature, which judges the times listed here with
// [attemptlimit.Wait]. Every limit counts under one lock, taken first:
// [LockClient], [LockLimit], or a row its store locks anyway, e.g. the
// member's.
package attemptstore

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/sqlc"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// Limit names a limit whose attempts the table holds.
type Limit string

// The limits, as the table's check names them, each with the keys it needs.
const (
	SignIn           Limit = "sign-in"           // a client; the typed email, or none at setup
	TOTP             Limit = "totp"              // a member
	Sending          Limit = "send"              // a member
	Registration     Limit = "registration"      // the email mailed
	ResetRequest     Limit = "reset-request"     // a client
	ResetLink        Limit = "reset-link"        // a member
	VerificationLink Limit = "verification-link" // a member
	TestMessage      Limit = "test-message"      // an administrator, counted for all together
)

const (
	// giveBackTimeout bounds giving an attempt back.
	giveBackTimeout = 5 * time.Second

	// cleanupBatch is the most attempts one [DeleteExpired] deletes, so one
	// statement stays short however many have piled up.
	cleanupBatch = 1000

	// cleanupGrace is how long after expiring an attempt is deleted. The
	// cleanup's clock is the worker's, and the API counts attempts with its
	// own; a worker clock running ahead by less than this cannot delete an
	// attempt the API still counts.
	cleanupGrace = time.Hour

	// limitsClearedAction is the audit event of [DeleteAll], which the
	// table's check names too.
	limitsClearedAction = "limits-cleared"
)

// Attempt is one attempt, with the keys its limit counts it by; nil is none.
type Attempt struct {
	Subject *string // an email, or a member's ID as [MemberSubject] writes it
	Client  *string // the client's prefix, as clientprefix.Parse writes it
	attemptlimit.Span
}

// MemberSubject returns the subject of the attempts of the member with id.
func MemberSubject(id memberid.ID) string {
	return strconv.FormatInt(id.Int64(), 10)
}

// LockClient makes the transactions that count client's attempts at limit
// take turns, until tx ends.
func LockClient(ctx context.Context, tx pgx.Tx, limit Limit, client string) error {
	return lockAttempts(ctx, tx, limit, string(limit)+":"+client)
}

// LockLimit makes the transactions that take it for limit take turns,
// whoever's attempts they count, until tx ends. It does not wait for
// [LockClient]: a limit uses one of the two, always the same.
func LockLimit(ctx context.Context, tx pgx.Tx, limit Limit) error {
	return lockAttempts(ctx, tx, limit, string(limit))
}

// lockAttempts takes the advisory lock key names, for a count of limit's
// attempts.
func lockAttempts(ctx context.Context, tx pgx.Tx, limit Limit, key string) error {
	if err := sqlc.New(tx).LockAttempts(ctx, key); err != nil {
		return fmt.Errorf("lock %s attempts: %w", limit, err)
	}
	return nil
}

// ListBySubject returns the times of subject's attempts at limit that still
// count at now, in any order.
func ListBySubject(ctx context.Context, tx pgx.Tx, limit Limit, subject string, now time.Time) ([]time.Time, error) {
	times, err := sqlc.New(tx).ListSubjectAttempts(ctx, sqlc.ListSubjectAttemptsParams{
		LimitName: string(limit), Subject: subject, Now: now,
	})
	if err != nil {
		return nil, fmt.Errorf("list %s attempts: %w", limit, err)
	}
	return times, nil
}

// ListByClient returns client's attempts at limit that still count at now,
// in any order.
//
// DESIGN: it returns whole attempts, though their callers read only the time
// and the subject: a feature's own type of attempt holds the
// [attemptlimit.Span] too, and one without its end would read as expired.
func ListByClient(ctx context.Context, tx pgx.Tx, limit Limit, client string, now time.Time) ([]Attempt, error) {
	rows, err := sqlc.New(tx).ListClientAttempts(ctx, sqlc.ListClientAttemptsParams{
		LimitName: string(limit), Client: client, Now: now,
	})
	if err != nil {
		return nil, fmt.Errorf("list %s attempts: %w", limit, err)
	}
	attempts := make([]Attempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, Attempt{
			Subject: row.Subject, Client: row.Client,
			Span: attemptlimit.Span{CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt},
		})
	}
	return attempts, nil
}

// ListByLimit returns every attempt at limit that still counts at now,
// whoever's it is, in any order, whole as [ListByClient] says.
func ListByLimit(ctx context.Context, tx pgx.Tx, limit Limit, now time.Time) ([]Attempt, error) {
	rows, err := sqlc.New(tx).ListLimitAttempts(ctx, sqlc.ListLimitAttemptsParams{LimitName: string(limit), Now: now})
	if err != nil {
		return nil, fmt.Errorf("list %s attempts: %w", limit, err)
	}
	attempts := make([]Attempt, 0, len(rows))
	for _, row := range rows {
		attempts = append(attempts, Attempt{
			Subject: row.Subject, Client: row.Client,
			Span: attemptlimit.Span{CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt},
		})
	}
	return attempts, nil
}

// CountClients returns how many clients made subject's attempts at limit that
// still count at now. It reads at most atMost of them, in no order, so when
// more count, the number can be too low.
func CountClients(ctx context.Context, pool *pgxpool.Pool, limit Limit, subject string, now time.Time, atMost int32) (int64, error) {
	clients, err := sqlc.New(pool).CountAttemptClients(ctx, sqlc.CountAttemptClientsParams{
		LimitName: string(limit), Subject: subject, Now: now, AtMost: atMost,
	})
	if err != nil {
		return 0, fmt.Errorf("count clients of %s attempts: %w", limit, err)
	}
	return clients, nil
}

// Insert saves attempt at limit and returns its ID, which is never 0. The
// table refuses an attempt without a key its limit counts by.
func Insert(ctx context.Context, tx pgx.Tx, limit Limit, attempt Attempt) (int64, error) {
	id, err := sqlc.New(tx).InsertAttempt(ctx, sqlc.InsertAttemptParams{
		LimitName: string(limit), Subject: attempt.Subject, Client: attempt.Client,
		CreatedAt: attempt.CreatedAt, ExpiresAt: attempt.ExpiresAt,
	})
	if err != nil {
		return 0, fmt.Errorf("insert %s attempt: %w", limit, err)
	}
	return id, nil
}

// Delete deletes the attempt with id, with the change that shows it was no
// failure. A missing one is harmless.
func Delete(ctx context.Context, tx pgx.Tx, id int64) error {
	if err := sqlc.New(tx).DeleteAttempt(ctx, id); err != nil {
		return fmt.Errorf("delete attempt %d: %w", id, err)
	}
	return nil
}

// DeleteBySubject deletes subject's attempts at limit, whatever their
// client.
func DeleteBySubject(ctx context.Context, tx pgx.Tx, limit Limit, subject string) error {
	err := sqlc.New(tx).DeleteSubjectAttempts(ctx, sqlc.DeleteSubjectAttemptsParams{LimitName: string(limit), Subject: subject})
	if err != nil {
		return fmt.Errorf("delete %s attempts: %w", limit, err)
	}
	return nil
}

// DeleteByLimit deletes every attempt at limit. To keep a request in progress
// from saving one after it, take the limit's lock first.
func DeleteByLimit(ctx context.Context, tx pgx.Tx, limit Limit) error {
	if err := sqlc.New(tx).DeleteLimitAttempts(ctx, string(limit)); err != nil {
		return fmt.Errorf("delete %s attempts: %w", limit, err)
	}
	return nil
}

// Reserve saves an attempt before the costly check it is for, e.g. of a
// password, and returns its ID. In one transaction it runs lock, which takes
// the lock the limit counts under, then reserve, which counts the earlier
// attempts and returns the ID [Insert] gave it, or an error that refuses the
// attempt. Either's error is returned as it is, and saves nothing.
//
// When the request ends while the transaction commits, nobody knows whether
// the attempt was saved, and no caller could give it back. Reserve then
// gives it back itself, as [GiveBack] does, and returns the commit's error,
// joined with the give-back's if that fails too. It runs lock again for
// that, so lock must use the context it is handed: the request's has ended.
func Reserve(ctx context.Context, pool *pgxpool.Pool, lock func(context.Context, pgx.Tx) error, reserve func(context.Context, pgx.Tx) (int64, error)) (int64, error) {
	// The insert's answer brings the ID before the commit is sent, so it is
	// known whenever the commit's outcome is not.
	var id int64
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lock(ctx, tx); err != nil {
			return err
		}
		saved, err := reserve(ctx, tx)
		if err != nil {
			return err
		}
		id = saved
		return nil
	})
	if err == nil {
		return id, nil
	}
	// Without an ID nothing was saved: only the commit can fail after it is
	// set.
	if id == 0 {
		return 0, err
	}
	return 0, errors.Join(err, giveBackUnanswered(ctx, pool, lock, id))
}

// giveBackUnanswered deletes the attempt with id, whose commit got no
// answer, under the lock it was saved under.
func giveBackUnanswered(ctx context.Context, pool *pgxpool.Pool, lock func(context.Context, pgx.Tx) error, id int64) error {
	ctx, cancel := giveBackContext(ctx)
	defer cancel()
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// 1. Take the lock again. PostgreSQL may still be committing, and the
		// first transaction holds the lock until it is done: a delete before
		// that would find no row, and the attempt would stay.
		if err := lock(ctx, tx); err != nil {
			return err
		}
		// 2. Delete the attempt, if it was saved.
		return sqlc.New(tx).DeleteAttempt(ctx, id)
	})
	if err != nil {
		return fmt.Errorf("give back attempt %d: %w", id, err)
	}
	return nil
}

// GiveBack deletes the attempt with id, which turned out to be no failure,
// also when ctx, its request's, has ended. A missing one is harmless.
func GiveBack(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	ctx, cancel := giveBackContext(ctx)
	defer cancel()
	if err := sqlc.New(pool).DeleteAttempt(ctx, id); err != nil {
		return fmt.Errorf("give back attempt %d: %w", id, err)
	}
	return nil
}

// giveBackContext returns a context to give an attempt back with. It keeps
// the values of ctx, a request's, but not its end, so it is open even when
// the client has gone. It ends [giveBackTimeout] from now, so a stuck
// database does not hold the request open, or when the function returned
// with it is called.
func giveBackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), giveBackTimeout)
}

// DeleteExpired deletes up to one batch of attempts that stopped counting at
// least cleanupGrace before now. It returns how many it deleted and whether
// more may remain.
func DeleteExpired(ctx context.Context, pool *pgxpool.Pool, now time.Time) (deleted int, more bool, err error) {
	rows, err := sqlc.New(pool).DeleteExpiredAttemptBatch(ctx, sqlc.DeleteExpiredAttemptBatchParams{
		ExpiredBy: now.Add(-cleanupGrace), BatchSize: cleanupBatch,
	})
	if err != nil {
		return 0, false, fmt.Errorf("delete expired attempts: %w", err)
	}
	// A short batch means none were left, apart from attempts another
	// transaction holds, which the next run deletes.
	return int(rows), rows == cleanupBatch, nil
}

// DeleteAll deletes every attempt at every limit, records the audit event
// limits-cleared with that, and returns how many attempts still counted at
// now at each limit, with no entry for a limit that had none.
//
// DESIGN: it leaves an attempt another transaction is deleting, so it waits
// for no one and can run beside a server. If that transaction then fails,
// its attempt stays, and a second run deletes it.
func DeleteAll(ctx context.Context, pool *pgxpool.Pool, now time.Time) (map[Limit]int64, error) {
	var rows []sqlc.DeleteAttemptsRow
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var err error
		if rows, err = sqlc.New(tx).DeleteAttempts(ctx, now); err != nil {
			return fmt.Errorf("delete attempts: %w", err)
		}
		// Recorded when nothing counted too: the event says that the command
		// ran. It names nobody, as the host operator is no member and no one
		// account is meant.
		if err := postgres.InsertAuditEvent(ctx, tx, now, limitsClearedAction, nil, nil); err != nil {
			return fmt.Errorf("record audit event: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	counted := make(map[Limit]int64, len(rows))
	for _, row := range rows {
		counted[Limit(row.LimitName)] = row.Count
	}
	return counted, nil
}
