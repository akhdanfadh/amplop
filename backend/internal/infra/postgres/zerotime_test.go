package postgres

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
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
	pool, err := Open(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test")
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

// A pool from [Open] returns a stored time in UTC in each form amplop reads
// one, and in pgx's own type, in the default query mode and the two that do
// not ask PostgreSQL for the parameter types.
func TestScanZone(t *testing.T) {
	// Given a time in another zone, and a pool from Open.
	at := time.Date(2026, time.December, 9, 10, 0, 0, 0, time.FixedZone("UTC+7", 7*60*60))
	want := at.UTC()
	modes := []pgx.QueryExecMode{pgx.QueryExecModeCacheStatement, pgx.QueryExecModeExec, pgx.QueryExecModeSimpleProtocol}
	pool, err := Open(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	for _, mode := range modes {
		t.Run(mode.String(), func(t *testing.T) {
			var one time.Time
			var pointer *time.Time
			var array, aggregate []time.Time
			var own pgtype.Timestamptz
			var bounds pgtype.Range[time.Time]

			// When a query returns it in each form.
			err := pool.QueryRow(t.Context(),
				"SELECT $1::timestamptz, $1::timestamptz, ARRAY[$1::timestamptz], $1::timestamptz, tstzrange($1::timestamptz, $1::timestamptz, '[]'), array_agg(x) FROM (VALUES ($1::timestamptz)) v(x)",
				mode, at).Scan(&one, &pointer, &array, &own, &bounds, &aggregate)
			require.NoError(t, err)

			// Then each is in UTC.
			assert.Equal(t, want, one, "a time")
			assert.Equal(t, &want, pointer, "a pointer to a time")
			assert.Equal(t, []time.Time{want}, array, "an array of times")
			assert.Equal(t, []time.Time{want}, aggregate, "an array_agg of times")
			assert.Equal(t, want, own.Time, "pgx's type")
			assert.Equal(t, want, bounds.Lower, "a range's lower bound")
			assert.Equal(t, want, bounds.Upper, "a range's upper bound")
		})
	}
}
