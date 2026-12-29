package dbosutil

import (
	"context"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/postgres"
)

// RestoreSteps returns an area's steps after a restore for [postgres.Migrate]:
// runs and rows, either nil for none, each handed a [Client] on the update's
// one session. That client saves jobs in the transaction rows is handed
// ([InTx]) and cancels runs; its [Client.Tx] refuses, and nobody closes it.
func RestoreSteps(runs func(ctx context.Context, jobs *Client) error, rows func(ctx context.Context, tx pgx.Tx, jobs *Client, restore postgres.Restore) error) postgres.RestoreSteps {
	var steps postgres.RestoreSteps
	if runs != nil {
		steps.Runs = func(ctx context.Context, jobs dbos.Context) error {
			return runs(ctx, &Client{client: jobs})
		}
	}
	if rows != nil {
		steps.Rows = func(ctx context.Context, tx pgx.Tx, jobs dbos.Context, restore postgres.Restore) error {
			return rows(ctx, tx, &Client{client: jobs}, restore)
		}
	}
	return steps
}

// CancelUnfinished cancels every run of workflow, and of each of more, that
// has not ended, whether it waits or was running. It is for a step after a
// restore ([RestoreSteps]), whose client ends with the update. It takes no
// context, so a shorter limit of the step's own does not stop it, unlike a call
// on [Client.Scoped]. It returns DBOS's error, after which some may be
// cancelled.
func (c *Client) CancelUnfinished(workflow string, more ...string) error {
	// Without a name DBOS would list the runs of every workflow, so the first is
	// a parameter of its own.
	runs, err := dbos.ListWorkflows(c.client, dbos.WithFilterName(append([]string{workflow}, more...)...),
		dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed),
		dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	if err != nil || len(runs) == 0 {
		return err
	}
	ids := make([]string, len(runs))
	for i, run := range runs {
		ids[i] = run.ID
	}
	return dbos.CancelWorkflows(c.client, ids)
}
