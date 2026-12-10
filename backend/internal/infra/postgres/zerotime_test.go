package postgres

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// A pool from [Open] refuses Go's zero time in each form amplop hands a
// time to PostgreSQL, and in pgx's own type, in the default query mode
// and the two that do not ask PostgreSQL for the parameter types. A set
// time, a nil pointer, NULL, and infinity pass.
func TestZeroTime(t *testing.T) {
	const timeSQL, timesSQL = "SELECT $1::timestamptz", "SELECT $1::timestamptz[]"
	set := time.Date(2026, time.December, 9, 0, 0, 0, 0, time.UTC)
	var zero time.Time
	modes := []pgx.QueryExecMode{pgx.QueryExecModeCacheStatement, pgx.QueryExecModeExec, pgx.QueryExecModeSimpleProtocol}
	refused := map[string]struct {
		sql string
		arg any
	}{
		"a time":                  {timeSQL, zero},
		"a pointer to a time":     {timeSQL, &zero},
		"an array of times":       {timesSQL, []time.Time{set, zero}},
		"pgx's type":              {timeSQL, pgtype.Timestamptz{Valid: true}},
		"a pointer to pgx's type": {timeSQL, &pgtype.Timestamptz{Valid: true}},
	}
	accepted := map[string]any{
		"a set time": set,
		// pgx writes NULL before the codec runs: this holds that on an
		// upgrade.
		"a nil pointer": (*time.Time)(nil),
		"NULL":          pgtype.Timestamptz{},
		// infinity's time is zero too, only its modifier lets it pass.
		"infinity": pgtype.Timestamptz{Valid: true, InfinityModifier: pgtype.Infinity},
	}
	pool, err := Open(t.Context(), databaseSettings(postgrestest.Empty(t)), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	for _, mode := range modes {
		for name, c := range refused {
			t.Run(mode.String()+"/refuses "+name, func(t *testing.T) {
				_, err := pool.Exec(t.Context(), c.sql, mode, c.arg)

				require.ErrorIs(t, err, errZeroTime)
			})
		}
		for name, arg := range accepted {
			t.Run(mode.String()+"/accepts "+name, func(t *testing.T) {
				_, err := pool.Exec(t.Context(), timeSQL, mode, arg)

				require.NoError(t, err)
			})
		}
	}

	// A batch takes its mode from the connection, so it runs in the
	// default one.
	t.Run("refuses a batch", func(t *testing.T) {
		batch := &pgx.Batch{}
		batch.Queue(timeSQL, set)
		batch.Queue(timeSQL, zero)

		err := pool.SendBatch(t.Context(), batch).Close()

		require.ErrorIs(t, err, errZeroTime)
	})
}
