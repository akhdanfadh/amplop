package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/postgres/sqlc"
)

// A held lock's connection checks.
const (
	lockPingInterval = 2 * time.Second
	// lockAnswerTimeout bounds how long PostgreSQL may take to answer one ping
	// of a held lock, or one question of a [Migrate] that waits for the
	// migration lock: as long as a request's deadline.
	lockAnswerTimeout = 10 * time.Second
	// releaseTimeout bounds letting go of a lock: in [HeldLock.Release],
	// the unlock and the close together; in [Migrate], the unlock alone.
	releaseTimeout = time.Second
)

// ErrLockHeld means another session holds the lock [HoldLock] or
// [HoldCopyLock] asked for.
var ErrLockHeld = errors.New("another database session holds the lock")

// HeldLock is a session's advisory lock, held on a connection of its own
// until [HeldLock.Release].
type HeldLock struct {
	// lost closes once a ping of the connection fails.
	lost chan struct{}
	// stop ends the goroutine that owns the connection.
	stop context.CancelFunc
	// done closes once that goroutine has unlocked and closed the
	// connection.
	done chan struct{}
}

// HoldLock connects to the database settings names, its connection named
// appName as [Open] names a pool's, and takes the advisory lock on key
// without waiting. key is text this package gives no meaning to. The
// lock lasts until [HeldLock.Release], or until the connection ends, which a failed ping
// reports on [HeldLock.Lost]. It returns [ErrLockHeld] if another session
// holds the lock, or the connection's error. A caller starts key with
// amplop. and its purpose, as every amplop lock's text does.
//
// DESIGN: it does not check that this release may run on the database, as
// [Open] does: it changes nothing there and hands out no connection, so a
// caller reaches the database's tables only through an opener that checks.
//
// DESIGN: one goroutine owns the connection, as a [pgx.Conn] is not safe
// for concurrent use: it pings every lockPingInterval and, on
// [HeldLock.Release], unlocks and closes. A holder that never releases
// keeps the lock until the process exits.
func HoldLock(ctx context.Context, settings Settings, appName, key string) (*HeldLock, error) {
	return holdLock(ctx, settings, appName, key, heldAlone)
}

// copyLock is the text of the copy lock, which every running copy holds.
const copyLock = "amplop.copy"

// HoldCopyLock takes, as [HoldLock] does, the copy lock, which says that a copy
// of amplop runs on the database settings names. Any number of copies hold it
// at once: it returns [ErrLockHeld] only if a session holds the lock alone,
// which nothing of amplop's does. A copy takes it after [Migrate] and before
// [Open], and keeps it for as long as it uses the database: a restored database
// is prepared only once no copy holds it ([CheckCopiesStopped]).
func HoldCopyLock(ctx context.Context, settings Settings, appName string) (*HeldLock, error) {
	return holdLock(ctx, settings, appName, copyLock, heldShared)
}

// lockMode says who may hold a lock beside its holder.
type lockMode int

const (
	// heldAlone lets no other session hold the lock.
	heldAlone lockMode = iota + 1
	// heldShared lets every other session hold the lock too, shared.
	heldShared
)

// holdLock is [HoldLock] in mode.
func holdLock(ctx context.Context, settings Settings, appName, key string, mode lockMode) (*HeldLock, error) {
	cfg, err := poolConfig(settings, appName)
	if err != nil {
		return nil, err
	}

	// The pool's connection settings, not pgx.Connect's: pgx sends a
	// parameter it does not know, e.g. the pool's pool_max_conns, to
	// PostgreSQL, which refuses it.
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		return nil, err
	}

	held, err := lockSession(ctx, conn, key, mode)
	if err == nil && !held {
		err = ErrLockHeld
	}
	if err != nil {
		closeConn(conn)
		return nil, err
	}

	watchCtx, stop := context.WithCancel(context.Background())
	l := &HeldLock{lost: make(chan struct{}), stop: stop, done: make(chan struct{})}
	go l.watch(watchCtx, conn, key, mode)
	return l, nil
}

// lockSession prepares conn's session and tries the lock on key in mode. It
// returns whether it got the lock, or conn's error.
func lockSession(ctx context.Context, conn *pgx.Conn, key string, mode lockMode) (bool, error) {
	if err := prepareConn(ctx, conn); err != nil {
		return false, err
	}

	// Keepalives end a vanished machine's session, which frees the lock.
	queries := sqlc.New(conn)
	if err := queries.SetKeepalives(ctx); err != nil {
		return false, err
	}
	return queries.TryLockSession(ctx, sqlc.TryLockSessionParams{Shared: mode == heldShared, Key: key})
}

// Lost returns a channel that closes once a ping of the lock's connection
// fails: from then on another session may hold the lock.
func (l *HeldLock) Lost() <-chan struct{} {
	return l.lost
}

// Release stops the pings, unlocks the lock, and closes its connection,
// waiting up to releaseTimeout in all.
func (l *HeldLock) Release() {
	l.stop()
	<-l.done
}

// watch pings conn until ctx ends, then unlocks key and closes conn.
func (l *HeldLock) watch(ctx context.Context, conn *pgx.Conn, key string, mode lockMode) {
	defer close(l.done)
	defer unlockAndClose(conn, key, mode)

	l.ping(ctx, conn)
	// A lost lock's connection waits here for Release like a held one.
	<-ctx.Done()
}

// ping pings conn every lockPingInterval until ctx ends or a ping fails,
// which closes l.lost.
func (l *HeldLock) ping(ctx context.Context, conn *pgx.Conn) {
	ticker := time.NewTicker(lockPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		pingCtx, cancel := context.WithTimeout(ctx, lockAnswerTimeout)
		err := conn.Ping(pingCtx)
		cancel()
		// A ping Release cut short is no loss.
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			close(l.lost)
			return
		}
	}
}

// unlockAndClose unlocks key on conn, which holds it in mode, then closes conn,
// within releaseTimeout.
func unlockAndClose(conn *pgx.Conn, key string, mode lockMode) {
	// One wait for both: where no pooler stands between, closing frees the
	// lock too, and pgx closes the socket even when the wait is over, so a
	// stop waits no longer on a connection that went quiet.
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()

	// Unlock first: a pooler may keep PostgreSQL's session open for its
	// next client after this connection closes.
	_ = sqlc.New(conn).UnlockSession(ctx, sqlc.UnlockSessionParams{Shared: mode == heldShared, Key: key})
	_ = conn.Close(ctx)
}

// closeConn closes conn, waiting up to releaseTimeout.
func closeConn(conn *pgx.Conn) {
	// Not the caller's context, which may have ended: closing only says
	// goodbye.
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()
	_ = conn.Close(ctx)
}
