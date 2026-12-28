package postgres

import (
	"crypto/rand"
	"io"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/exec"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"amplop/internal/testkit/deployimage"
)

// leaveProcess is a shell script that leaves a process behind, as a health
// check Docker killed does: its parent has ended, so Linux hands it to the
// container's first process. It ends with 2, as pg_isready does when the
// server does not answer
// (https://www.postgresql.org/docs/18/app-pg-isready.html, "Exit Status").
// The script waits until the first process has taken that, and fails if it
// does not within about 10 seconds.
const leaveProcess = `
leftover=$(sh -c '(exit 2) & echo $!')
for try in $(seq 100); do
	[ -e "/proc/$leftover" ] || exit 0
	sleep 0.1
done
echo "process $leftover is still there"
exit 1`

// The PostgreSQL deploy/compose.yaml runs, under an init process as it is
// there, keeps its connections when a process left behind in its container
// ends with an error.
func TestLeftoverProcess(t *testing.T) {
	// Given a PostgreSQL of the test's own, as a crash would end every other
	// test's connections too, and a client connected to it.
	image, err := deployimage.Ref("postgres")
	require.NoError(t, err)
	underInit, err := deployimage.Init("postgres")
	require.NoError(t, err)
	server, err := tcpostgres.Run(t.Context(), image,
		tcpostgres.BasicWaitStrategies(),
		tcpostgres.WithPassword(rand.Text()),
		testcontainers.WithHostConfigModifier(func(hc *container.HostConfig) {
			hc.Init = &underInit
		}))
	testcontainers.CleanupContainer(t, server)
	require.NoError(t, err)
	url, err := server.ConnectionString(t.Context(), "sslmode=disable")
	require.NoError(t, err)
	connected, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer connected.Close(t.Context())

	// When a process is left behind and ends.
	code, output, err := server.Exec(t.Context(), []string{"sh", "-c", leaveProcess}, exec.Multiplexed())
	require.NoError(t, err)
	printed, err := io.ReadAll(output)
	require.NoError(t, err)
	require.Zero(t, code, "%s", printed)

	// Then a new client can connect, and the first one still is.
	// NOTE: The order matters: PostgreSQL's first process deals with a
	// process that ended before it takes a connection, so the second check
	// cannot come too early (18.7, from its source, not documented:
	// https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/postmaster/postmaster.c#L1692-L1697).
	added, err := pgx.Connect(t.Context(), url)
	if assert.NoError(t, err) {
		assert.NoError(t, added.Close(t.Context()))
	}
	assert.NoError(t, connected.Ping(t.Context()))
}
