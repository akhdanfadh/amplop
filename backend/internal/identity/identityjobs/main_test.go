package identityjobs

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

var discard = slog.New(slog.DiscardHandler)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), logger)
		},
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// newWorker opens a worker on url as the executor id with the kit's
// settings, registers the jobs of services on it, retrying as waits says,
// and returns it.
func newWorker(url, id string, services Services, waits Waits, logger *slog.Logger) (*dbosutil.Worker, error) {
	worker, err := dbosutil.NewWorker(databaseSettings(url), "amplop test", id, dbosutil.DefaultSettings(), logger)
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
