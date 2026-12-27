package attemptstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/microtime"
)

// now is the time these tests count from.
var now = time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)

// The table saves an attempt only at a limit it knows and with the keys that
// limit counts by: one without them would count for nobody, and the limit
// would never refuse.
func TestAttemptChecks(t *testing.T) {
	pool := migratedPool(t)
	const checkViolation = "23514" // PostgreSQL's error code for a failed CHECK
	span := attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	subject, client := new("member@example.com"), new("192.0.2.1/32")
	// insert saves attempt at limit and rolls it back.
	insert := func(t *testing.T, limit Limit, attempt Attempt) error {
		t.Helper()
		tx, err := pool.Begin(t.Context())
		require.NoError(t, err)
		defer tx.Rollback(t.Context()) //nolint:errcheck // Nothing here is kept, and a failed insert has already ended the transaction.
		_, err = Insert(t.Context(), tx, limit, attempt)
		return err
	}

	// The keys an attempt has: both, the client's, the subject's, or none.
	type keys struct{ both, client, subject, none bool }
	for limit, saved := range map[Limit]keys{
		SignIn:           {both: true, client: true},
		ResetRequest:     {client: true},
		Registration:     {subject: true},
		TOTP:             {subject: true},
		Sending:          {subject: true},
		ResetLink:        {subject: true},
		VerificationLink: {subject: true},
		"sing-in":        {},
	} {
		for _, c := range []struct {
			name    string
			attempt Attempt
			saved   bool
		}{
			{"a subject and a client", Attempt{Subject: subject, Client: client, Span: span}, saved.both},
			{"a client alone", Attempt{Client: client, Span: span}, saved.client},
			{"a subject alone", Attempt{Subject: subject, Span: span}, saved.subject},
			{"no key", Attempt{Span: span}, saved.none},
		} {
			t.Run(string(limit)+" with "+c.name, func(t *testing.T) {
				// When the attempt is saved.
				err := insert(t, limit, c.attempt)

				// Then the table takes it, or its check refuses it.
				if c.saved {
					require.NoError(t, err)
					return
				}
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, checkViolation, pgErr.Code)
			})
		}
	}

	for name, attempt := range map[string]Attempt{
		"a subject with an uppercase letter": {Subject: new("Member@example.com"), Client: client, Span: span},
		// It would count for no time at all, which a span of no limit has.
		"an attempt that ends as it starts": {Client: client, Span: attemptlimit.NewSpan(now)},
	} {
		t.Run(name, func(t *testing.T) {
			// When the attempt is saved.
			err := insert(t, SignIn, attempt)

			// Then the table's check refuses it.
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, checkViolation, pgErr.Code)
		})
	}
}

// Limits share the table and not their counts: a member's or a client's
// attempts are listed and deleted at the one limit asked for, however many
// other limits hold the same key. A listed attempt is whole, as it was saved.
func TestLimitsApart(t *testing.T) {
	// Given a member's attempts at two limits that count members, and a
	// client's at two that count clients.
	pool := migratedPool(t)
	member, client := "42", "192.0.2.1/32"
	tx, err := pool.Begin(t.Context())
	require.NoError(t, err)
	defer tx.Rollback(t.Context()) //nolint:errcheck // The test reads everything inside the transaction and keeps nothing.
	span := attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	for _, limit := range []Limit{TOTP, Sending} {
		_, err := Insert(t.Context(), tx, limit, Attempt{Subject: &member, Span: span})
		require.NoError(t, err)
	}
	for _, limit := range []Limit{SignIn, ResetRequest} {
		_, err := Insert(t.Context(), tx, limit, Attempt{Client: &client, Span: span})
		require.NoError(t, err)
	}
	// counted returns how many attempts each limit counts.
	counted := func() map[Limit]int {
		counts := map[Limit]int{}
		for _, limit := range []Limit{TOTP, Sending} {
			times, err := ListBySubject(t.Context(), tx, limit, member, now)
			require.NoError(t, err)
			counts[limit] = len(times)
		}
		for _, limit := range []Limit{SignIn, ResetRequest} {
			ofClient, err := ListByClient(t.Context(), tx, limit, client, now)
			require.NoError(t, err)
			ofAll, err := ListByLimit(t.Context(), tx, limit, now)
			require.NoError(t, err)
			assert.Equal(t, ofClient, ofAll)
			for _, listed := range ofClient {
				listed.CreatedAt, listed.ExpiresAt = listed.CreatedAt.UTC(), listed.ExpiresAt.UTC()
				assert.Equal(t, Attempt{Client: &client, Span: span}, listed)
			}
			counts[limit] = len(ofClient)
		}
		return counts
	}
	require.Equal(t, map[Limit]int{TOTP: 1, Sending: 1, SignIn: 1, ResetRequest: 1}, counted())

	// When the member's are deleted at one limit, and all of another.
	require.NoError(t, DeleteBySubject(t.Context(), tx, TOTP, member))
	err = DeleteByLimit(t.Context(), tx, SignIn)

	// Then the other limits still count theirs.
	require.NoError(t, err)
	assert.Equal(t, map[Limit]int{TOTP: 0, Sending: 1, SignIn: 0, ResetRequest: 1}, counted())
}

// saveAttempts saves n sign-in attempts of client that expire at expiresAt.
func saveAttempts(t *testing.T, db postgrestest.Querier, client string, n int, expiresAt time.Time) {
	t.Helper()
	// The query returns a row, so a Querier can run the insert.
	var saved int
	require.NoError(t, db.QueryRow(t.Context(), `WITH saved AS (
			INSERT INTO transient.attempts (limit_name, client, created_at, expires_at)
			SELECT 'sign-in', $1, $2::timestamptz - interval '15 minutes', $2 FROM generate_series(1, $3) RETURNING id)
		SELECT count(*) FROM saved`, client, expiresAt, n).Scan(&saved))
	require.Equal(t, n, saved)
}

// savedClients returns the client of each saved attempt, in order.
func savedClients(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), "SELECT client FROM transient.attempts ORDER BY client")
	require.NoError(t, err)
	clients, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return clients
}

// An attempt is deleted an hour after it stopped counting, a batch at a
// time, and one another transaction holds is left for a later run instead of
// waited for.
func TestDeleteExpired(t *testing.T) {
	// Given one attempt more than a batch that expired an hour ago, one held
	// by another transaction, one that expired a second later, and one that
	// still counts.
	pool := migratedPool(t)
	due := now.Add(-cleanupGrace)
	saveAttempts(t, pool, "expired", cleanupBatch+1, due)
	saveAttempts(t, pool, "held", 1, due)
	saveAttempts(t, pool, "within the hour", 1, due.Add(time.Second))
	saveAttempts(t, pool, "counted", 1, now.Add(time.Second))
	holder, err := pool.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after the test's own rollback it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM transient.attempts WHERE client = 'held' FOR UPDATE")
	require.NoError(t, err)

	// When the cleanup runs until it says no more may remain.
	type batch struct {
		deleted int
		more    bool
	}
	run := func() batch {
		var got batch
		err := postgrestest.NotBlocked(t, pool, func() (err error) {
			got.deleted, got.more, err = DeleteExpired(t.Context(), pool, now)
			return err
		}, "the cleanup waited for the held attempt")
		require.NoError(t, err)
		return got
	}
	batches := []batch{run(), run()}

	// Then only the free ones that expired an hour ago are gone, and the
	// held one goes once released.
	assert.Equal(t, []batch{{cleanupBatch, true}, {1, false}}, batches)
	assert.Equal(t, []string{"counted", "held", "within the hour"}, savedClients(t, pool))
	require.NoError(t, holder.Rollback(t.Context()))
	assert.Equal(t, batch{1, false}, run())
	assert.Equal(t, []string{"counted", "within the hour"}, savedClients(t, pool))
}

// A count of clients reads no more attempts than it is told to, however many
// there are.
func TestCountClientsAtMost(t *testing.T) {
	// Given attempts at one email from four clients, one each.
	pool := migratedPool(t)
	email := "member@example.com"
	require.NoError(t, pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		for i := range 4 {
			client := fmt.Sprintf("192.0.2.%d/32", i)
			if _, err := Insert(t.Context(), tx, SignIn, Attempt{Subject: &email, Client: &client, Span: attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(time.Minute)}}); err != nil {
				return err
			}
		}
		return nil
	}))

	for atMost, want := range map[int32]int64{3: 3, 4: 4, 5: 4} {
		t.Run(fmt.Sprintf("at most %d", atMost), func(t *testing.T) {
			// When
			clients, err := CountClients(t.Context(), pool, SignIn, email, now, atMost)

			// Then
			require.NoError(t, err)
			assert.Equal(t, want, clients)
		})
	}
}

// Deleting every attempt leaves the one another transaction is deleting,
// without waiting for it, and records one audit event.
func TestDeleteAll(t *testing.T) {
	// Given three attempts that count, one of which a request is deleting,
	// and one that expired.
	pool := migratedPool(t)
	saveAttempts(t, pool, "held", 1, now.Add(time.Second))
	saveAttempts(t, pool, "counted", 2, now.Add(time.Second))
	saveAttempts(t, pool, "expired", 1, now)
	holder, err := pool.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after the test's own rollback it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "DELETE FROM transient.attempts WHERE client = 'held'")
	require.NoError(t, err)

	// When every attempt is deleted.
	var counted map[Limit]int64
	err = postgrestest.NotBlocked(t, pool, func() (err error) {
		counted, err = DeleteAll(t.Context(), pool, now)
		return err
	}, "the delete waited for the held attempt")

	// Then only those that still counted are reported, the event is saved at
	// the time given, and the held attempt is there once its own delete fails.
	require.NoError(t, err)
	assert.Equal(t, map[Limit]int64{SignIn: 2}, counted)
	var events int
	require.NoError(t, pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_events WHERE action = 'limits-cleared' AND occurred_at = $1", now).Scan(&events))
	assert.Equal(t, 1, events)
	require.NoError(t, holder.Rollback(t.Context()))
	assert.Equal(t, []string{"held"}, savedClients(t, pool))
}

// The attempts go only together with their record in the audit log.
func TestDeleteAllUnrecorded(t *testing.T) {
	// Given an attempt, and a database that takes no audit event.
	pool := migratedPool(t)
	saveAttempts(t, pool, "counted", 1, now.Add(time.Second))
	_, err := pool.Exec(t.Context(), "ALTER TABLE audit_events ADD CONSTRAINT refuse_all CHECK (false)")
	require.NoError(t, err)

	// When every attempt is deleted.
	_, err = DeleteAll(t.Context(), pool, now)

	// Then the error says what failed, and the attempt stays.
	require.ErrorContains(t, err, "record audit event: ")
	require.ErrorContains(t, err, "refuse_all")
	assert.Equal(t, []string{"counted"}, savedClients(t, pool))
}

// An attempt is given back with a context that outlives its request, so one
// whose client has gone is still given back, but ends after
// [giveBackTimeout], so a stuck database holds no request open.
func TestGiveBackContext(t *testing.T) {
	// The clock of a synctest bubble is fake, so nothing waits.
	synctest.Test(t, func(t *testing.T) {
		// Given a request that has already ended.
		type key struct{}
		request, end := context.WithCancel(context.WithValue(t.Context(), key{}, "the request's value"))
		end()

		// When its attempt is to be given back.
		giveBack, cancel := giveBackContext(request)
		defer cancel()

		// Then the context is open, with the request's values, until the
		// bound.
		require.NoError(t, giveBack.Err())
		assert.Equal(t, "the request's value", giveBack.Value(key{}))
		time.Sleep(giveBackTimeout - time.Nanosecond)
		synctest.Wait()
		require.NoError(t, giveBack.Err())
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assert.ErrorIs(t, giveBack.Err(), context.DeadlineExceeded)
	})
}

// statementDeadlines records when the context of each statement a connection
// sends ends, the zero time for never. pgx calls it as a statement starts,
// with the context the statement runs under (pgx.QueryTracer).
type statementDeadlines struct{ ends []time.Time }

func (d *statementDeadlines) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	end, _ := ctx.Deadline()
	d.ends = append(d.ends, end)
	return ctx
}

func (*statementDeadlines) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Each way to give an attempt back sends every statement with a deadline, at
// most [giveBackTimeout] after the call. The request's own end does not stop
// them, so without a deadline a stuck database would hold the request open.
func TestGiveBackDeadline(t *testing.T) {
	config := migratedPool(t).Config()
	config.AfterConnect = nil // It sends statements of its own.
	for _, c := range []struct {
		name       string
		call       func(ctx context.Context, pool *pgxpool.Pool) error
		statements int
	}{
		{"after a check", func(ctx context.Context, pool *pgxpool.Pool) error { return GiveBack(ctx, pool, 7) }, 1},
		// The transaction's begin and commit, the lock, and the delete.
		{"after a commit with no answer", func(ctx context.Context, pool *pgxpool.Pool) error {
			return giveBackUnanswered(ctx, pool, func(ctx context.Context, tx pgx.Tx) error { return LockLimit(ctx, tx, SignIn) }, 7)
		}, 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a request with no deadline.
			sent := &statementDeadlines{}
			traced := config.Copy()
			traced.ConnConfig.Tracer = sent
			pool, err := pgxpool.NewWithConfig(t.Context(), traced)
			require.NoError(t, err)
			t.Cleanup(pool.Close)

			// When its attempt is given back.
			err = c.call(t.Context(), pool)
			returned := microtime.Now()

			// Then no statement could have run longer than the bound.
			require.NoError(t, err)
			require.Len(t, sent.ends, c.statements)
			for _, end := range sent.ends {
				require.False(t, end.IsZero(), "a statement has no deadline")
				assert.False(t, end.After(returned.Add(giveBackTimeout)), "a statement could run until %s", end)
			}
		})
	}
}

// A refused attempt was never saved, so Reserve returns the refusal as it is
// and starts no give-back, which could hold the request 5 seconds longer. A
// lock that cannot be taken refuses the same way.
func TestReserveRefused(t *testing.T) {
	pool := migratedPool(t)
	refusal := errors.New("refused by the test")
	for _, c := range []struct {
		name    string
		lock    error // what the lock returns
		reserve error // what the reservation returns
		counts  int   // how often the reservation is asked
	}{
		{"by the count", nil, refusal, 1},
		{"by the lock", refusal, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a limit that refuses at c's step.
			locks, counts := 0, 0
			lock := func(context.Context, pgx.Tx) error {
				locks++
				return c.lock
			}
			reserve := func(context.Context, pgx.Tx) (int64, error) {
				counts++
				return 0, c.reserve
			}

			// When an attempt is reserved.
			id, err := Reserve(t.Context(), pool, lock, reserve)

			// Then the refusal comes back unchanged, after the one transaction.
			assert.Zero(t, id)
			assert.Same(t, refusal, err)
			assert.Equal(t, 1, locks)
			assert.Equal(t, c.counts, counts)
		})
	}
}

// An attempt whose commit failed is deleted only under its lock. Without the
// lock, PostgreSQL may still be committing it, and the delete would miss it:
// the error then says which attempt may stay.
func TestReserveGiveBackUnlocked(t *testing.T) {
	// Given a database that refuses the commit of an attempt, and a lock that
	// can be taken for the reservation and not again.
	pool := migratedPool(t)
	_, err := pool.Exec(t.Context(), `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'commit refused'; END $$;
		CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON transient.attempts DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()`)
	require.NoError(t, err)
	locked := errors.New("locked by the test")
	locks := 0
	lock := func(context.Context, pgx.Tx) error {
		locks++
		if locks == 1 {
			return nil
		}
		return locked
	}
	var saved int64

	// When an attempt is reserved.
	id, err := Reserve(t.Context(), pool, lock, func(ctx context.Context, tx pgx.Tx) (int64, error) {
		var err error
		saved, err = Insert(ctx, tx, SignIn, Attempt{Client: new("192.0.2.1/32"), Span: attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(time.Minute)}})
		return saved, err
	})

	// Then the error holds both failures, and names the attempt.
	assert.Zero(t, id)
	require.ErrorContains(t, err, "commit refused")
	require.ErrorIs(t, err, locked)
	require.ErrorContains(t, err, fmt.Sprintf("give back attempt %d: ", saved))
	assert.Equal(t, 2, locks)
}

// A statement that fails says which limit's attempts, or which attempt, it
// was about, and keeps its cause, so the one line that logs a request's error
// names both.
func TestErrorsNameWhatFailed(t *testing.T) {
	// Given a transaction that has ended, on which every statement fails, and
	// the context of a request that has.
	pool := migratedPool(t)
	tx, err := pool.Begin(t.Context())
	require.NoError(t, err)
	require.NoError(t, tx.Rollback(t.Context()))
	ended, end := context.WithCancel(t.Context())
	end()

	for _, c := range []struct {
		name  string
		call  func() error
		cause error
		want  string // what the error starts with
	}{
		{"LockClient", func() error { return LockClient(t.Context(), tx, SignIn, "192.0.2.1/32") }, pgx.ErrTxClosed, "lock sign-in attempts: "},
		{"LockLimit", func() error { return LockLimit(t.Context(), tx, Registration) }, pgx.ErrTxClosed, "lock registration attempts: "},
		{"ListBySubject", func() error {
			_, err := ListBySubject(t.Context(), tx, TOTP, "42", now)
			return err
		}, pgx.ErrTxClosed, "list totp attempts: "},
		{"ListByClient", func() error {
			_, err := ListByClient(t.Context(), tx, ResetRequest, "192.0.2.1/32", now)
			return err
		}, pgx.ErrTxClosed, "list reset-request attempts: "},
		{"ListByLimit", func() error {
			_, err := ListByLimit(t.Context(), tx, Registration, now)
			return err
		}, pgx.ErrTxClosed, "list registration attempts: "},
		{"Insert", func() error {
			_, err := Insert(t.Context(), tx, Sending, Attempt{Subject: new("42"), Span: attemptlimit.Span{CreatedAt: now, ExpiresAt: now.Add(time.Minute)}})
			return err
		}, pgx.ErrTxClosed, "insert send attempt: "},
		{"Delete", func() error { return Delete(t.Context(), tx, 7) }, pgx.ErrTxClosed, "delete attempt 7: "},
		{"DeleteBySubject", func() error { return DeleteBySubject(t.Context(), tx, ResetLink, "42") }, pgx.ErrTxClosed, "delete reset-link attempts: "},
		{"DeleteByLimit", func() error { return DeleteByLimit(t.Context(), tx, VerificationLink) }, pgx.ErrTxClosed, "delete verification-link attempts: "},
		{"CountClients", func() error {
			_, err := CountClients(ended, pool, SignIn, "member@example.com", now, 1)
			return err
		}, context.Canceled, "count clients of sign-in attempts: "},
		{"DeleteExpired", func() error {
			_, _, err := DeleteExpired(ended, pool, now)
			return err
		}, context.Canceled, "delete expired attempts: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When its statement fails.
			err := c.call()

			// Then the error names what failed, and keeps why.
			require.ErrorIs(t, err, c.cause)
			assert.Truef(t, strings.HasPrefix(err.Error(), c.want), "%q does not start with %q", err, c.want)
		})
	}

	// A give-back goes on once its request has ended, and DeleteAll begins
	// its own transaction, so only the database can fail their statements.
	_, err = pool.Exec(t.Context(), "ALTER TABLE transient.attempts RENAME TO attempts_gone")
	require.NoError(t, err)
	for _, c := range []struct {
		name string
		call func() error
		want string // what the error starts with
	}{
		{"GiveBack", func() error { return GiveBack(t.Context(), pool, 7) }, "give back attempt 7: "},
		{"DeleteAll", func() error {
			_, err := DeleteAll(t.Context(), pool, now)
			return err
		}, "delete attempts: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When its statement meets a database that has lost the table.
			err := c.call()

			// Then the error names what failed, and keeps PostgreSQL's.
			const undefinedTable = "42P01" // PostgreSQL's error code for a table that does not exist
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, undefinedTable, pgErr.Code)
			assert.Truef(t, strings.HasPrefix(err.Error(), c.want), "%q does not start with %q", err, c.want)
		})
	}
}
