package server

import (
	"context"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/testkit/deployguide"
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

// The operator's guide names each limit in the words the command prints, and
// says which ones it leaves.
func TestDeployGuide(t *testing.T) {
	// Given what the log shows of each limit, which finds its rows.
	inLog := map[attemptstore.Limit][]string{
		attemptstore.SignIn:           {"problem=sign-in-throttled"},
		attemptstore.TOTP:             {"problem=totp-throttled"},
		attemptstore.Registration:     {"problem=registration-throttled", `outcome="skipped: the address is over its limits"`},
		attemptstore.ResetRequest:     {"problem=password-reset-throttled"},
		attemptstore.ResetLink:        {`outcome="skipped: the account is over its limits"`},
		attemptstore.VerificationLink: {"problem=email-verification-throttled"},
		attemptstore.Sending:          {"problem=send-throttled"},
		attemptstore.TestMessage:      {"problem=test-message-throttled"},
	}
	left := []string{"problem=connect-throttled", "problem=sync-throttled", "problem=searches-running", "problem=too-many-requests", `msg="session cap reached"`}

	for _, cleared := range clearedLimits {
		require.NotEmpty(t, inLog[cleared.limit], cleared.limit)
		for _, line := range inLog[cleared.limit] {
			// When the row of a limit the command clears is read.
			row := deployguide.Limit(t, line)

			// Then it has the printed words, and says that it is cleared. Two
			// limits on one count say after a comma what tells them apart.
			counts, _, _ := strings.Cut(row.Limit, ",")
			assert.Equal(t, cleared.counts, counts)
			assert.Equal(t, "clears it", row.ClearLimits, line)
		}
	}

	for _, line := range left {
		// When the row of a limit it leaves is read.
		row := deployguide.Limit(t, line)

		// Then it says so.
		assert.Equal(t, "leaves it", row.ClearLimits, line)
	}
}

// failingWriter is an output that takes nothing, e.g. a closed pipe.
type failingWriter struct{}

var errOutput = errors.New("output refused by the test")

func (failingWriter) Write([]byte) (int, error) { return 0, errOutput }

// An operator whose clear-limits failed reads why.
func TestClearLimitsFails(t *testing.T) {
	// Given
	migrated := databaseSettings(postgrestest.Migrated(t))
	noAttempts := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), noAttempts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	_, err = conn.Exec(t.Context(), "DROP TABLE transient.attempts")
	require.NoError(t, err)
	for _, c := range []struct {
		name     string
		database postgres.Settings
		output   io.Writer
		// wantAs takes an error of the kind wanted, for a failure whose
		// words are a library's.
		wantAs any
		want   string
	}{
		{"no database answers", postgres.Settings{URL: "postgres://amplop@127.0.0.1:1/amplop?sslmode=disable"}, io.Discard, new(*pgconn.ConnectError), ""},
		{"the attempts cannot be deleted", databaseSettings(noAttempts), io.Discard, nil, "delete attempts: "},
		{"the output takes nothing", migrated, failingWriter{}, nil, errOutput.Error()},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When
			err := ClearLimits(t.Context(), c.database, c.output, microtime.Now)

			// Then
			require.ErrorContains(t, err, c.want)
			if c.wantAs != nil {
				assert.ErrorAs(t, err, c.wantAs)
			}
		})
	}
}
