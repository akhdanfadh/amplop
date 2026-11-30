package postgres

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/passwordhash"
	"amplop/internal/postgrestest"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Migrations{Up: Migrate, DownTo: downTo})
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
