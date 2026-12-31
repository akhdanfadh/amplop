package main

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// Every command that opens the database refuses one a later release keeps
// this one out of, with what to do and nothing before it, and changes
// nothing: not the database, the content folder, or the search index. A new
// command joins the table.
func TestCommandsRefuse(t *testing.T) {
	cases := map[string]struct {
		args []string
		// opensNone marks a command that opens no database.
		opensNone bool
		// refusesNone marks record-restore, whose reason is at
		// [postgres.ConnectAndRecordRestore].
		refusesNone bool
	}{
		"start":             {},
		"migrate":           {},
		"record-restore":    {refusesNone: true},
		"start-maintenance": {},
		"end-maintenance":   {},
		"check-health":      {opensNone: true},
		"check-ready":       {opensNone: true},
		"export-openapi":    {opensNone: true},
		"recover-admin":     {args: []string{"admin@example.com"}},
		"clear-limits":      {},
		"rebuild-search":    {},
	}
	var names []string
	for _, command := range commands {
		names = append(names, command.name)
	}
	require.ElementsMatch(t, names, slices.Collect(maps.Keys(cases)), "this test's table does not name every command, and only those")
	for name, c := range cases {
		if c.opensNone || c.refusesNone {
			continue
		}
		t.Run(name+" refuses", func(t *testing.T) {
			// Given a database that needs a later release and holds an attempt
			// to clear, no content folder yet, and a stand-in for the search
			// index that counts requests.
			url := postgrestest.Migrated(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			_, err = conn.Exec(t.Context(), "UPDATE oldest_program SET newest_migration = 1000000, release = 'v9.8.7'")
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), "INSERT INTO transient.attempts (limit_name, client, created_at, expires_at) VALUES ('sign-in', '192.0.2.1', now(), now() + interval '1 hour')")
			require.NoError(t, err)
			setStartEnv(t, freeAddr(t), url, "")
			folder := filepath.Join(t.TempDir(), "content")
			t.Setenv("AMPLOP_CONTENT_FOLDER", folder)
			var asked atomic.Int64
			search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked.Add(1)
				http.NotFound(w, r)
			}))
			defer search.Close()
			t.Setenv("AMPLOP_MEILISEARCH_URL", search.URL)
			before := databaseRows(t, conn)

			// When it runs. The time limit only ends a command that was not
			// refused, e.g. a copy that serves.
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			err = run(ctx, append([]string{name}, c.args...), discard)

			// Then
			var database string
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT current_database()").Scan(&database))
			require.EqualError(t, err, `the database "`+database+`" needs amplop v9.8.7 or a later release: start one of those. To run this release, restore a backup from before the upgrade`)
			assert.Equal(t, before, databaseRows(t, conn))
			assert.NoDirExists(t, folder)
			assert.Zero(t, asked.Load(), "the search index was asked")
		})
	}
}

// databaseRows returns every row of conn's database as text, by table.
func databaseRows(t *testing.T, conn *pgx.Conn) map[string][]string {
	t.Helper()
	rows, err := conn.Query(t.Context(), "SELECT format('%I.%I', schemaname, tablename) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')")
	require.NoError(t, err)
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)

	content := map[string][]string{}
	for _, table := range tables {
		rows, err := conn.Query(t.Context(), "SELECT t::text FROM "+table+" t ORDER BY 1")
		require.NoError(t, err)
		content[table], err = pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, err)
	}
	return content
}
