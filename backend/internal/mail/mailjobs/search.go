package mailjobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
)

// The search index's workflows' names in DBOS's tables, where enqueued
// runs outlive the code that made them. Their runs use [searchQueue].
const (
	searchIndexingWorkflow       = "amplop.search-indexing"
	searchAccountRemovalWorkflow = "amplop.search-account-removal"
)

// The search index's jobs' step names, which DBOS records for each run. A
// run an older release left unfinished resumes on this one only while they
// stay the same (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
const (
	indexMessagesStep = "index messages"
	removeAccountStep = "remove account"
	listOwnersStep    = "list owners"
	rebuildMemberStep = "rebuild member"
)

// SearchIndexingInput is the search indexing workflow's input: the
// messages a transaction changed, by ID, and their member. The steps read
// the messages when they run, so the input names no mail.
type SearchIndexingInput struct {
	OwnerUserID int64
	MessageIDs  []uuid.UUID
}

// SearchAccountRemovalInput is the search account removal workflow's
// input: a member's disconnected account.
type SearchAccountRemovalInput struct {
	OwnerUserID int64
	AccountID   int64
}

// searchPartition returns the partition of [searchQueue] that owner's runs
// share, so they run one at a time.
func searchPartition(owner memberid.ID) string {
	return strconv.FormatInt(owner.Int64(), 10)
}

// runSearchIndexing brings input's messages up to date in the index, one step
// per batch of [search.BatchSize] retried as retries says, and returns how
// many it took. When a step keeps failing past the retries, it logs to
// logger and returns the step's error; the messages are then out of date in
// the index until they change again or the index is rebuilt.
func runSearchIndexing(ctx dbos.Context, searches *search.Service, input SearchIndexingInput, retries dbosutil.Retries, logger *slog.Logger) (int, error) {
	ids := input.MessageIDs
	for len(ids) > 0 {
		batch := ids[:min(len(ids), search.BatchSize)]
		ids = ids[len(batch):]
		// Indexing is repeat-safe: it writes what PostgreSQL holds when it
		// runs, so a repeat writes the same or newer.
		_, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (struct{}, error) {
			return struct{}{}, searches.IndexMessages(stepCtx, memberid.From(input.OwnerUserID), batch)
		}, append(retries.Options(), dbos.WithStepName(indexMessagesStep))...)
		if err != nil {
			if ctx.Err() == nil {
				logger.WarnContext(ctx, "search indexing failed", "user_id", input.OwnerUserID, "err", err)
			}
			return 0, err
		}
	}
	return len(input.MessageIDs), nil
}

// runSearchAccountRemoval removes input's account from the index, retrying as
// retries says. When the index keeps failing past the retries, it logs to
// logger and returns the index's error; a search's total then still counts
// the account's messages, though it shows none, until the index is rebuilt.
func runSearchAccountRemoval(ctx dbos.Context, searches *search.Service, input SearchAccountRemovalInput, retries dbosutil.Retries, logger *slog.Logger) error {
	// Removing is repeat-safe: an account with no documents left removes
	// nothing.
	_, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (struct{}, error) {
		return struct{}{}, searches.RemoveAccount(stepCtx, memberid.From(input.OwnerUserID), input.AccountID)
	}, append(retries.Options(), dbos.WithStepName(removeAccountStep))...)
	if err != nil && ctx.Err() == nil {
		logger.WarnContext(ctx, "search account removal failed", "user_id", input.OwnerUserID, "account_id", input.AccountID, "err", err)
	}
	return err
}

// The search rebuild's names in DBOS's tables. A rebuild of every member
// runs on [searchRebuildQueue] when amplop rebuild-search asks for it, and
// nightly on its schedule; each member's rebuild runs on [searchQueue], in
// the member's partition.
const (
	searchRebuildWorkflow         = "amplop.search-rebuild"
	searchRebuildScheduleWorkflow = "amplop.search-rebuild-schedule"
	searchRebuildSchedule         = "amplop.search-rebuild.nightly"
	searchMemberRebuildWorkflow   = "amplop.search-member-rebuild"

	// searchRebuildCron fires at 03:00 UTC every day, not at 02:00, when
	// the daily cleanups run: the rebuild reads the content store the
	// unused content's cleanup lists. The deploy guide gives the hour,
	// which an operator plans around. DBOS's cron has a seconds field
	// first.
	searchRebuildCron = "0 0 3 * * *"
	// searchRebuildPeriod is the time between two of searchRebuildCron's
	// runs.
	searchRebuildPeriod = 24 * time.Hour
)

// searchRebuildScheduleSpec is the nightly search rebuild's schedule,
// read in UTC.
var searchRebuildScheduleSpec = dbos.ScheduleSpec{
	ScheduleName: searchRebuildSchedule,
	Schedule:     searchRebuildCron,
	CronTimezone: "UTC",
	WorkflowName: searchRebuildScheduleWorkflow,
}

// searchMemberRebuildInput is a member's search rebuild workflow's input:
// the member whose index it rebuilds.
type searchMemberRebuildInput struct {
	OwnerUserID int64
}

// SearchRebuildOutput is what a rebuild of every member did, summed over
// the members whose rebuild succeeded, as [search.Rebuilt] counts them.
type SearchRebuildOutput struct {
	Members   int
	Messages  int
	Leftovers int
	Removed   int
}

// registerSearch registers the workflows that write to the search index and
// rebuild it, takes runs from both search queues, and schedules the rebuild
// of every member nightly. It returns, joined, the kit's errors listening to
// the queues and the error saving the schedule.
//
// DESIGN: The nightly run tries to repair what live indexing cannot see went
// wrong, e.g. its runs that gave up while Meilisearch was down. amplop asks
// for no run of a night the worker was down. A run for a night the next has
// overtaken lists no owners, so at most one late rebuild works. A run that
// fails or waits leaves the repair to a later one. The nightly run rewrites
// every message each night, which a small install's mail makes cheap; at a
// larger scale, compare first, e.g. counts, and rebuild only the members
// that differ.
func registerSearch(w *dbosutil.Worker, searches *search.Service, retries dbosutil.Retries, logger *slog.Logger) error {
	indexing := func(ctx dbos.Context, input SearchIndexingInput) (int, error) {
		return runSearchIndexing(ctx, searches, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), indexing, dbos.WithWorkflowName(searchIndexingWorkflow))
	removal := func(ctx dbos.Context, input SearchAccountRemovalInput) (struct{}, error) {
		return struct{}{}, runSearchAccountRemoval(ctx, searches, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), removal, dbos.WithWorkflowName(searchAccountRemovalWorkflow))
	member := func(ctx dbos.Context, input searchMemberRebuildInput) (search.Rebuilt, error) {
		return runSearchMemberRebuild(ctx, searches, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), member, dbos.WithWorkflowName(searchMemberRebuildWorkflow))
	all := func(ctx dbos.Context, _ struct{}) (SearchRebuildOutput, error) {
		return runSearchRebuild(ctx, searches.OwnersToRebuild, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), all, dbos.WithWorkflowName(searchRebuildWorkflow))
	scheduled := func(ctx dbos.Context, input dbos.ScheduledWorkflowInput) (SearchRebuildOutput, error) {
		owners := func(stepCtx context.Context) ([]memberid.ID, error) {
			// Of the late runs DBOS starts together
			// (dbosutil.Worker.AddSchedule), only the newest night's lists
			// owners: its rebuild repairs what the others would.
			if time.Since(input.ScheduledTime) >= searchRebuildPeriod {
				return nil, nil
			}
			return searches.OwnersToRebuild(stepCtx)
		}
		return runSearchRebuild(ctx, owners, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), scheduled, dbos.WithWorkflowName(searchRebuildScheduleWorkflow))

	// All three, whatever one returns: a worker with an error here does not
	// start, so a schedule saved beside it changes nothing.
	return errors.Join(w.Listen(searchQueue), w.Listen(searchRebuildQueue), w.AddSchedule(searchRebuildScheduleSpec))
}

// runSearchRebuild rebuilds every member's index: it lists the owners a
// rebuild covers with ownersToRebuild, which may return none, retrying as
// retries says, then, one owner at a time, enqueues their rebuild in their
// partition of [searchQueue] and waits for it. It returns what they did.
// When it cannot list the owners or enqueue a member's rebuild, it returns
// that error at once; when members' rebuilds failed, it returns an error
// naming them, once every one ended. It logs either to logger, unless the
// worker is stopping.
//
// DESIGN: It runs outside every member's partition, so it can wait for
// the members' runs, which wait their turn behind the members' live
// indexing.
func runSearchRebuild(ctx dbos.Context, ownersToRebuild func(context.Context) ([]memberid.ID, error), retries dbosutil.Retries, logger *slog.Logger) (SearchRebuildOutput, error) {
	// giveUp logs err, unless the worker is stopping and the run resumes later.
	giveUp := func(err error) (SearchRebuildOutput, error) {
		if ctx.Err() == nil {
			logger.WarnContext(ctx, "search rebuild failed", "err", err)
		}
		return SearchRebuildOutput{}, err
	}

	// 1. List the owners once: a resumed run keeps what it listed.
	owners, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) ([]int64, error) {
		ids, err := ownersToRebuild(stepCtx)
		if err != nil {
			return nil, err
		}
		// Numbers, as DBOS saves them: an ID refuses JSON.
		saved := make([]int64, len(ids))
		for n, id := range ids {
			saved[n] = id.Int64()
		}
		return saved, nil
	}, append(retries.Options(), dbos.WithStepName(listOwnersStep))...)
	if err != nil {
		return giveUp(err)
	}

	// 2. Rebuild one member at a time. Meilisearch works through one queue, so
	// side by side they would end no sooner, and every member's new mail would
	// wait for all of them; one at a time, it waits only for their own. Count
	// the failed rather than stop at the first, so every member gets rebuilt.
	var output SearchRebuildOutput
	var failed []int64
	for _, owner := range owners {
		// DBOS records it as a step of this run, so a resumed run enqueues
		// none twice.
		handle, err := dbos.Enqueue[search.Rebuilt](ctx, searchQueue, searchMemberRebuildWorkflow, searchMemberRebuildInput{OwnerUserID: owner},
			dbos.WithEnqueueQueuePartitionKey(searchPartition(memberid.From(owner))),
		)
		if err != nil {
			return giveUp(err)
		}
		rebuilt, err := handle.GetResult()
		if ctx.Err() != nil {
			// Stopping: DBOS keeps the run pending whatever it returns, and it
			// resumes its wait later. Going on would log the last member as
			// failed.
			return SearchRebuildOutput{}, ctx.Err()
		}
		if err != nil {
			failed = append(failed, owner)
			continue
		}
		output.Members++
		output.Messages += rebuilt.Messages
		output.Leftovers += rebuilt.Leftovers
		if rebuilt.Removed {
			output.Removed++
		}
	}
	if len(failed) > 0 {
		logger.WarnContext(ctx, "search rebuild failed", "user_ids", failed)
		return output, fmt.Errorf("search rebuild failed for %d of %d members, user IDs %v", len(failed), len(owners), failed)
	}
	return output, nil
}

// runSearchMemberRebuild rebuilds input's member's index, retrying as retries
// says, and returns what it did. When the rebuild keeps failing past the
// retries, it logs to logger and returns the error; the member's index then
// stays as it was, partly rebuilt, until another rebuild.
func runSearchMemberRebuild(ctx dbos.Context, searches *search.Service, input searchMemberRebuildInput, retries dbosutil.Retries, logger *slog.Logger) (search.Rebuilt, error) {
	// One step for the whole member, not one per batch: a step DBOS
	// recorded is skipped when the run resumes, though the index it wrote
	// to may since have been replaced, e.g. by a new, empty Meilisearch.
	// An interrupted step was not recorded, so a resumed run repeats the
	// member whole, which a rebuild allows. A finished step is reused even
	// so: an index replaced after it waits for another rebuild, the nightly
	// one or that of the restore steps.
	rebuilt, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (search.Rebuilt, error) {
		return searches.RebuildOwner(stepCtx, memberid.From(input.OwnerUserID))
	}, append(retries.Options(), dbos.WithStepName(rebuildMemberStep))...)
	if err != nil && ctx.Err() == nil {
		logger.WarnContext(ctx, "search member rebuild failed", "user_id", input.OwnerUserID, "err", err)
	}
	return rebuilt, err
}

// EnqueueSearchIndexing saves, in tx, the search indexing workflow for
// member owner's messages with ids on the search queue, in owner's
// partition, so it commits or rolls back with tx. Cancelling ctx stops its
// statements. It returns DBOS's error, after which tx is aborted and must
// roll back.
func (c *Client) EnqueueSearchIndexing(ctx context.Context, tx pgx.Tx, owner memberid.ID, ids []uuid.UUID) error {
	input := SearchIndexingInput{OwnerUserID: owner.Int64(), MessageIDs: ids}
	_, err := dbos.Enqueue[int](c.client.DBOS(), searchQueue, searchIndexingWorkflow, input,
		append(dbosutil.InTx(ctx, tx), dbos.WithEnqueueQueuePartitionKey(searchPartition(owner)))...)
	return err
}

// EnqueueSearchAccountRemoval saves, in tx, the search account removal
// workflow for member owner's account accountID on the search queue, in
// owner's partition, so it commits or rolls back with tx. Cancelling ctx
// stops its statements. It returns DBOS's error, after which tx is aborted
// and must roll back.
func (c *Client) EnqueueSearchAccountRemoval(ctx context.Context, tx pgx.Tx, owner memberid.ID, accountID int64) error {
	input := SearchAccountRemovalInput{OwnerUserID: owner.Int64(), AccountID: accountID}
	_, err := dbos.Enqueue[struct{}](c.client.DBOS(), searchQueue, searchAccountRemovalWorkflow, input,
		append(dbosutil.InTx(ctx, tx), dbos.WithEnqueueQueuePartitionKey(searchPartition(owner)))...)
	return err
}

// RebuildSearch asks the worker to rebuild every member's search index, on
// the queue searchRebuildQueue, and waits until the rebuild ends, for at
// most timeout and until ctx ends. It returns what the rebuild did, or its
// error, which names the members whose rebuild failed. When it stops
// waiting first, the rebuild goes on in the worker, and it returns an
// error saying so; when it stops while still queueing it, the rebuild runs
// only if the queueing had been saved.
func (c *Client) RebuildSearch(ctx context.Context, timeout time.Duration) (SearchRebuildOutput, error) {
	// Every step runs with a copy of DBOS's context that timeout and ctx's
	// end cancel, as in SyncScheduleSucceeded.
	scoped, release := c.client.Scoped(ctx, timeout)
	defer release()

	// 1. Queue the rebuild in a transaction of the client's own, which
	// scoped's end stops even while a lock elsewhere holds the insert.
	handle, err := c.enqueueRebuild(scoped)
	if err != nil && scoped.Err() != nil {
		return SearchRebuildOutput{}, fmt.Errorf("stopped queueing the search rebuild, which runs only if it was saved: %w", err)
	}
	if err != nil {
		return SearchRebuildOutput{}, err
	}

	// 2. Wait for it.
	output, err := handle.GetResult()
	if err != nil && scoped.Err() != nil {
		return SearchRebuildOutput{}, fmt.Errorf("stopped waiting for search rebuild %s, which goes on in the worker: %w", handle.GetWorkflowID(), err)
	}
	return output, err
}

// enqueueRebuild saves a rebuild of every member on searchRebuildQueue, in
// a transaction on a connection of its own, all with ctx, and returns its
// handle, which waits with ctx. It returns the connection's, the
// transaction's, or DBOS's error, after which nothing is saved unless the
// commit itself was cut short.
func (c *Client) enqueueRebuild(ctx dbos.Context) (dbos.WorkflowHandle[SearchRebuildOutput], error) {
	var handle dbos.WorkflowHandle[SearchRebuildOutput]
	err := c.client.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		handle, err = dbos.Enqueue[SearchRebuildOutput](ctx, searchRebuildQueue, searchRebuildWorkflow, struct{}{},
			dbosutil.InTx(ctx, tx)...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("queue the search rebuild: %w", err)
	}
	return handle, nil
}
