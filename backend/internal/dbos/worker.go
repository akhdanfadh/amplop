// Package dbos holds amplop's background jobs: it registers them on the
// job kit's worker, and saves them through the kit's client.
//
// DESIGN: Feature packages never import DBOS; this package registers their
// workflows and calls their plain methods as steps. The SDK's package is
// also named dbos, so code here reads dbos.X as the SDK.
package dbos

import (
	"fmt"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"amplop/internal/infra/dbosutil"
)

// Services holds the feature operations amplop's workflows call; package
// server fills it, as it fills httpapi.Services. A nil field leaves its
// part of a workflow out, e.g. in tests.
type Services struct {
	EmailVerificationCleanup    expired
	RegistrationCleanup         expired
	PasswordResetCleanup        expired
	PasswordResetAttemptCleanup expired
	ConnectStateCleanup         expired
	RecoveryNotices             recoveryNotices
	PasswordResetLinks          passwordResetLinks
	PasswordChangedNotices      passwordChangedNotices
	AccountRemovals             accountRemovals
	OutgoingMessages            outgoingMessages
	FullSyncs                   fullSyncs
	Polls                       polls
	SyncSchedule                dueSyncs
	// MessageContent is the store the content deletions delete from.
	MessageContent        contentStore
	MessageContentCleanup expired
	// MessageBodies fetches messages' bodies in the background, for the
	// accounts the minute's body schedule finds them due.
	MessageBodies bodyFetches
	// SearchIndex keeps members' search indexes in step with their mail.
	SearchIndex searchIndex
	// SearchRebuild rebuilds members' search indexes, when asked and
	// nightly. Each member's rebuild runs on the search queue, which a
	// worker takes runs from only with [Services.SearchIndex] set too.
	SearchRebuild searchRebuild
}

// Register adds amplop's jobs to w: the queues they run on, the workflows
// calling services, waiting and retrying as jobs says and logging to
// logger, and their cleanups and schedules. It returns an error once w
// has launched, and DBOS's error saving a queue or a schedule.
func Register(w *dbosutil.Worker, services Services, jobs Jobs, logger *slog.Logger) error {
	// Every queue is saved whatever is configured: serve saves runs on
	// them whether or not a worker runs them. A saved one keeps the limits
	// an operator gave it.
	for _, queue := range []string{emailQueue, googleQueue, googleSendQueue, contentQueue, searchRebuildQueue} {
		if err := w.AddQueue(queue, dbos.QueueConflictNeverUpdate); err != nil {
			return fmt.Errorf("register queue %s: %w", queue, err)
		}
	}
	if err := addSearchQueue(w); err != nil {
		return fmt.Errorf("register queue %s: %w", searchQueue, err)
	}

	if err := addCleanups(w, services); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := registerSyncSchedule(w, services.SyncSchedule); err != nil {
		return fmt.Errorf("schedule sync: %w", err)
	}
	if err := registerMessageBodiesSchedule(w, services.MessageBodies, logger); err != nil {
		return fmt.Errorf("schedule message bodies: %w", err)
	}
	if err := registerSearchRebuild(w, services.SearchRebuild, jobs.SearchRetries, logger); err != nil {
		return fmt.Errorf("schedule search rebuild: %w", err)
	}

	if err := registerRecoveryNotice(w, services.RecoveryNotices, jobs, logger); err != nil {
		return err
	}
	if err := registerPasswordResetLink(w, services.PasswordResetLinks, jobs.LinkRetries, logger); err != nil {
		return err
	}
	if err := registerPasswordChangedNotice(w, services.PasswordChangedNotices, jobs.NoticeRetries, logger); err != nil {
		return err
	}
	if err := registerAccountRemoval(w, services.AccountRemovals, jobs.RevokeRetries, logger); err != nil {
		return err
	}
	if err := registerContentDeletion(w, services.MessageContent, jobs.ContentRetries, logger); err != nil {
		return err
	}
	if err := registerAccountContentDeletion(w, services.MessageContent, jobs.ContentRetries, logger); err != nil {
		return err
	}
	if err := registerOutgoingMessage(w, services.OutgoingMessages, jobs, logger); err != nil {
		return err
	}
	if err := registerSync(w, services.FullSyncs, services.Polls, jobs.SyncRetries, logger); err != nil {
		return err
	}
	if err := registerMessageBodies(w, services.MessageBodies, logger); err != nil {
		return err
	}
	return registerSearch(w, services.SearchIndex, jobs.SearchRetries, logger)
}
