// Package deployguide reads docker/README.md for tests: the table of limits,
// so each limit's own test can hold the operator's numbers to the code's, and
// the SQL statements, so a test can run what an operator would.
package deployguide

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/duration"
)

// Row is one limit's row of the table, by its columns.
type Row struct {
	Limit       string // what it counts
	AtMost      string // its numbers, and for whom
	PersonSees  string
	InLog       string // what finds it in the log, e.g. problem=send-throttled
	ClearLimits string // whether amplop clear-limits clears it
}

// Limit returns the table's one row with inLog in its column on the log, and
// fails t when there is none or more than one.
func Limit(t testing.TB, inLog string) Row {
	t.Helper()
	var found []Row
	for _, row := range Rows(t) {
		if row.InLog == inLog {
			found = append(found, row)
		}
	}
	require.Len(t, found, 1, "docker/README.md, \"Limits\", needs one row with `%s`", inLog)
	return found[0]
}

// Rows returns the table's rows, its heading first: the guide has no other
// table of five columns.
func Rows(t testing.TB) []Row {
	t.Helper()
	guide, err := os.ReadFile(guideFile())
	require.NoError(t, err)

	var rows []Row
	for line := range strings.Lines(string(guide)) {
		cells := strings.Split(strings.TrimSpace(line), " | ")
		if len(cells) != 5 {
			continue
		}
		rows = append(rows, Row{strings.TrimPrefix(cells[0], "| "), cells[1], cells[2], strings.Trim(cells[3], "`"), strings.TrimSuffix(cells[4], " |")})
	}
	return rows
}

// Words returns limits as the table writes them, e.g. "30 in 15 minutes, 200
// in 24 hours".
func Words(limits ...attemptlimit.Limit) string {
	var words []string
	for _, limit := range limits {
		words = append(words, fmt.Sprintf("%d in %s", limit.Max, duration.Words(limit.Window)))
	}
	return strings.Join(words, ", ")
}

// Statement returns the one SQL statement of the guide's commands that
// contains text, and fails t when there is none or more than one. It finds a
// statement that a line gives psql as -c "<statement>".
func Statement(t testing.TB, text string) string {
	t.Helper()
	guide, err := os.ReadFile(guideFile())
	require.NoError(t, err)

	var found []string
	for line := range strings.Lines(string(guide)) {
		_, quoted, isCommand := strings.Cut(line, ` -c "`)
		statement, _, closed := strings.Cut(quoted, `"`)
		if isCommand && closed && strings.Contains(statement, text) {
			found = append(found, statement)
		}
	}
	require.Len(t, found, 1, "docker/README.md needs one psql command with %q", text)
	return found[0]
}

// guideFile returns docker/README.md's path.
func guideFile() string {
	// From this source file's path, as deployimage finds compose.yaml.
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "docker", "README.md")
}
