// Package mailjobs holds the mail area's background jobs: it registers
// them on the job kit's worker, and saves them through the kit's client.
//
// DESIGN: Feature packages never import DBOS; this package registers their
// workflows and calls their plain methods as steps.
package mailjobs

import (
	"fmt"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider"
)

// Services holds the mail operations the area's jobs call; package mail
// fills it, beside mailapi.Services. A nil field other than Syncs,
// MessageContent and OutgoingMessages leaves its part of a workflow out,
// e.g. in tests.
type Services struct {
	// Accounts cleans up connect states and, while it offers Gmail, revokes
	// disconnected accounts' tokens; the worker then takes runs from
	// googleQueue.
	Accounts *connectedaccount.Service
	// OutgoingMessages sends members' messages, while Accounts offers
	// Gmail. Register does not check it, as for Syncs.
	OutgoingMessages *outgoingmessage.Service
	// Syncs runs synchronization's steps and picks the accounts due, while
	// Accounts offers Gmail. mail.New always sets it; Register does not
	// check, so with Accounts offering Gmail a nil Syncs fails the first
	// run.
	Syncs *mailsync.Service
	// ContentStore is the store the content deletions delete from.
	ContentStore contentStore
	// MessageContent cleans up content no message uses and, while Accounts
	// offers Gmail, fetches messages' bodies in the background, for the
	// accounts the minute's body schedule finds them due. Register does not
	// check the second, as for Syncs.
	MessageContent *messagecontent.Service
	// SearchIndex keeps members' search indexes in step with their mail.
	SearchIndex searchIndex
	// SearchRebuild rebuilds members' search indexes, when asked and
	// nightly. Each member's rebuild runs on the search queue, which a
	// worker takes runs from only with [Services.SearchIndex] set too.
	SearchRebuild searchRebuild
}

// Register adds the mail area's jobs to w: the queues they run on, the
// workflows calling services, waiting and retrying as waits says and
// logging to logger, and their cleanups and schedules. It returns an error
// once w has launched, and DBOS's error saving a queue or a schedule.
func Register(w *dbosutil.Worker, services Services, waits Waits, logger *slog.Logger) error {
	// Every queue is saved whatever is configured: a copy in the role api
	// saves runs on them whether or not a worker runs them. A saved one
	// keeps the limits an operator gave it.
	for _, queue := range []string{googleQueue, googleSendQueue, contentQueue, searchRebuildQueue} {
		if err := w.AddQueue(queue, dbos.QueueConflictNeverUpdate); err != nil {
			return fmt.Errorf("register queue %s: %w", queue, err)
		}
	}
	if err := addSearchQueue(w); err != nil {
		return fmt.Errorf("register queue %s: %w", searchQueue, err)
	}

	// Gmail's jobs run only where Gmail is offered.
	offersGmail := services.Accounts != nil && services.Accounts.Offers(provider.Gmail)

	if err := addConnectStateCleanup(w, services.Accounts); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := addUnusedContentCleanup(w, services.MessageContent); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	// Elsewhere the schedules an earlier start may have saved are deleted,
	// so no run fires for a workflow this worker lacks.
	if offersGmail {
		if err := registerSyncSchedule(w, services.Syncs); err != nil {
			return fmt.Errorf("schedule sync: %w", err)
		}
		if err := registerMessageBodiesSchedule(w, services.MessageContent, logger); err != nil {
			return fmt.Errorf("schedule message bodies: %w", err)
		}
	} else {
		if err := w.RemoveSchedule(syncSchedule); err != nil {
			return fmt.Errorf("schedule sync: %w", err)
		}
		if err := w.RemoveSchedule(messageBodiesSchedule); err != nil {
			return fmt.Errorf("schedule message bodies: %w", err)
		}
	}
	if err := registerSearchRebuild(w, services.SearchRebuild, waits.SearchRetries, logger); err != nil {
		return fmt.Errorf("schedule search rebuild: %w", err)
	}

	if err := registerContentDeletion(w, services.ContentStore, waits.ContentRetries, logger); err != nil {
		return err
	}
	if err := registerAccountContentDeletion(w, services.ContentStore, waits.ContentRetries, logger); err != nil {
		return err
	}
	if offersGmail {
		registerSync(w, services.Syncs, waits.SyncRetries, logger)
		registerMessageBodies(w, services.MessageContent, logger)
		if err := registerOutgoingMessage(w, services.OutgoingMessages, waits, logger); err != nil {
			return err
		}
	}
	if err := registerSearch(w, services.SearchIndex, waits.SearchRetries, logger); err != nil {
		return err
	}

	// googleQueue carries removal, sync and body runs: a worker without
	// Gmail that listened would claim runs it cannot run.
	if !offersGmail {
		return nil
	}
	registerAccountRemoval(w, services.Accounts, waits.RevokeRetries, logger)
	return w.Listen(googleQueue)
}

// Queues group workflows that share a limit. Enqueuers name them, so they
// are fixed like the workflows' names.
const (
	// googleQueue runs the workflows that call Google for background work,
	// e.g. revoking a disconnected account's token.
	googleQueue = "amplop.google"

	// googleSendQueue runs the workflows that send members' messages through
	// Gmail. A run keeps its place in a queue's limit until it ends, and
	// priority orders only waiting runs, so a member's send would wait
	// behind long runs on googleQueue were it there.
	googleSendQueue = "amplop.google-send"

	// contentQueue runs the workflows that delete message content from
	// the content store, which call no provider.
	contentQueue = "amplop.content"

	// searchQueue runs the workflows that write to the search index, one
	// at a time for each member and side by side for different members.
	searchQueue = "amplop.search"

	// searchRebuildQueue runs the rebuilds of every member's search index
	// that amplop rebuild-search asks for. Each waits for the members'
	// rebuilds on searchQueue, so it cannot run in a member's partition.
	searchRebuildQueue = "amplop.search-rebuild"
)

// addSearchQueue saves [searchQueue] on w, partitioned by member with one
// run at a time in each partition, and saves those settings over any
// saved before. It returns DBOS's error saving it.
//
// DESIGN: unlike the other queues' limits, one run at a time per member
// is what keeps the index correct, not a load setting: a search run reads
// the messages when it runs, so the last run writes the latest state only
// while no two of a member's runs overlap. Every start therefore restores
// it, and a runtime change lasts only until the next start.
func addSearchQueue(w *dbosutil.Worker) error {
	return w.AddQueue(searchQueue, dbos.QueueConflictAlwaysUpdate, dbos.WithPartitionConcurrency(1))
}
