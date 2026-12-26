package server

import (
	"errors"
	"io"
	"regexp"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// amplop clear-limits prints every limit the table of attempts takes.
func TestClearedLimits(t *testing.T) {
	// Given the limit names in the table's check, the only quoted words there.
	var check string
	conn, err := pgx.Connect(t.Context(), postgrestest.Migrated(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(t.Context()) })
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'attempts_limit_keys'").Scan(&check))
	var want []attemptstore.Limit
	for _, name := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(check, -1) {
		want = append(want, attemptstore.Limit(name[1]))
	}

	// When
	var got []attemptstore.Limit
	for _, cleared := range clearedLimits {
		got = append(got, cleared.limit)
	}

	// Then
	require.NotEmpty(t, want)
	assert.ElementsMatch(t, slices.Compact(slices.Sorted(slices.Values(want))), got)
}

// failingWriter is an output that takes nothing, e.g. a closed pipe.
type failingWriter struct{}

var errOutput = errors.New("output refused by the test")

func (failingWriter) Write([]byte) (int, error) { return 0, errOutput }

// An operator whose clear-limits failed reads why.
func TestClearLimitsFails(t *testing.T) {
	migrated := databaseSettings(postgrestest.Migrated(t))
	for _, c := range []struct {
		name     string
		database postgres.Settings
		output   io.Writer
		want     string
	}{
		{"no database answers", postgres.Settings{URL: "postgres://amplop@127.0.0.1:1/amplop?sslmode=disable"}, io.Discard, "connect to the database: "},
		{"the database was never migrated", databaseSettings(postgrestest.Empty(t)), io.Discard, "delete attempts: "},
		{"the output takes nothing", migrated, failingWriter{}, errOutput.Error()},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When
			err := ClearLimits(t.Context(), c.database, c.output, microtime.Now)

			// Then
			assert.ErrorContains(t, err, c.want)
		})
	}
}
