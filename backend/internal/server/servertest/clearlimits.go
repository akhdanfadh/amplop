package servertest

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/server"
)

// ClearLimits runs amplop clear-limits on the deployment's database and
// clock and returns what the command wrote.
func (d *Deployment) ClearLimits(t testing.TB) string {
	t.Helper()
	var written strings.Builder
	require.NoError(t, server.ClearLimits(t.Context(), databaseSettings(d.dbURL), &written, d.Clock.Now))
	return written.String()
}
