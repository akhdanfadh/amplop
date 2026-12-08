package mailjobs

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

var discard = slog.New(slog.DiscardHandler)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{Up: postgres.Migrate})
}

// newWorker opens a worker on url as the executor id with the kit's
// settings, registers the jobs of services on it, waiting and retrying as
// waits says, and returns it.
func newWorker(url, id string, services Services, waits Waits, logger *slog.Logger) (*dbosutil.Worker, error) {
	worker, err := dbosutil.NewWorker(url, id, dbosutil.DefaultSettings(), logger)
	if err != nil {
		return nil, err
	}
	if err := Register(worker, services, waits, logger); err != nil {
		return nil, errors.Join(err, worker.Shutdown())
	}
	return worker, nil
}

// wait bounds every wait for a workflow in these tests.
const wait = 10 * time.Second

// workflowStatus returns the status DBOS recorded for workflow id at url,
// e.g. PENDING.
func workflowStatus(t *testing.T, url, id string) string {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	var status string
	err = conn.QueryRow(t.Context(), "SELECT status FROM dbos.workflow_status WHERE workflow_uuid = $1", id).Scan(&status)
	require.NoError(t, err)
	return status
}

// quick returns policy with its waits shortened to a millisecond, keeping
// how many retries it has.
func quick(policy dbosutil.Retries) dbosutil.Retries {
	policy.Base, policy.Ceiling = time.Millisecond, time.Millisecond
	return policy
}
