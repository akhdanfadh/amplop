package dbosutil

import (
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// A client needs the workflow tables amplop migrate creates.
func TestClientUnmigrated(t *testing.T) {
	_, err := NewClient(t.Context(), postgrestest.Empty(t), discard)

	require.ErrorContains(t, err, "is at schema version 0")
}

// A client's own transaction connects as a pool does, so a pool's setting
// in the URL, which PostgreSQL itself does not know, does not stop it.
func TestClientTxPoolSetting(t *testing.T) {
	dbURL, err := url.Parse(postgrestest.Migrated(t))
	require.NoError(t, err)
	query := dbURL.Query()
	query.Set("pool_max_conns", "4")
	dbURL.RawQuery = query.Encode()
	client, err := NewClient(t.Context(), dbURL.String(), discard)
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })

	err = client.Tx(t.Context(), func(pgx.Tx) error { return nil })

	require.NoError(t, err)
}
