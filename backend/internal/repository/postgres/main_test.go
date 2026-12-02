package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/passwordhash"
	"amplop/internal/postgrestest"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{Up: Migrate, DownTo: downTo})
}

// downTo undoes the migrations above version at url.
func downTo(ctx context.Context, url string, version int64) error {
	db, err := sql.Open("pgx", url)
	if err != nil {
		return err
	}
	defer db.Close()

	provider, err := newProvider(db)
	if err != nil {
		return err
	}
	_, err = provider.DownTo(ctx, version)
	return err
}

// hashPassword returns password's Argon2id hash, failing the test on an
// error.
func hashPassword(t *testing.T, password string) string {
	t.Helper()
	hash, err := passwordhash.Hash(t.Context(), password)
	require.NoError(t, err)
	return hash
}

// holdInCallback runs run in a goroutine and waits until run calls the
// pause function it is given, from a callback that holds a lock, e.g. a
// storage method's. db is any connection to run's database. pause returns
// nil once finish is called, or the test context's error once the test
// ends. finish returns run's error, the same on every call. It fails the
// test if run ends without calling pause, or waits for a lock before it,
// as [postgrestest.NotBlocked] does.
func holdInCallback(t *testing.T, db postgrestest.Querier, run func(pause func() error) error) (finish func() error) {
	t.Helper()

	ready, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	err := postgrestest.NotBlocked(t, db, func() error {
		go func() {
			done <- run(func() error {
				close(ready)
				select {
				case <-release:
					return nil
				// Or the test's end: a callback still paused holds its
				// connection, and closing the pool would wait for it forever.
				case <-t.Context().Done():
					return t.Context().Err()
				}
			})
		}()
		select {
		case <-ready:
			return nil
		case err := <-done:
			return fmt.Errorf("run ended before its callback, returning %v", err)
		}
	}, "run waited for a lock before its callback")
	require.NoError(t, err)
	return sync.OnceValue(func() error {
		close(release)
		return <-done
	})
}

// waitFor waits for group, failing the test as a hang, saying msgAndArgs,
// as [postgrestest.Receive] does.
func waitFor(t *testing.T, group *sync.WaitGroup, msgAndArgs ...any) {
	t.Helper()

	waited := make(chan struct{})
	go func() {
		group.Wait()
		close(waited)
	}()
	postgrestest.Receive(t, waited, msgAndArgs...)
}
