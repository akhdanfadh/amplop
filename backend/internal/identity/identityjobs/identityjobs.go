// Package identityjobs holds the identity area's background jobs: it
// registers them on the job kit's worker, and saves them through the
// kit's client.
//
// DESIGN: Feature packages never import DBOS; this package registers their
// workflows and calls their plain methods as steps.
package identityjobs

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/dbosutil"
)

// emailQueue runs every workflow that sends amplop's own email, so one
// limit on it, e.g. sends at once, protects the SMTP account. Enqueuers
// name it, so it is fixed like the workflows' names.
const emailQueue = "amplop.email"

// Services holds the identity operations the area's jobs call; package
// identity fills it, beside identityapi.Services. A nil field leaves its
// job out, e.g. in tests.
type Services struct {
	EmailVerification *emailverification.Service
	Registration      *registration.Service
	Session           *session.Service
	TOTP              *totp.Service
	PasswordReset     *passwordreset.Service
	RecoveryNotices   *recovery.Service
}

// Register adds the identity area's jobs to w: the queue they run on, the
// workflows calling services, waiting and retrying as waits says and
// logging to logger, and their cleanups. It returns an error once w has
// launched, and DBOS's error saving the queue or a schedule.
func Register(w *dbosutil.Worker, services Services, waits Waits, logger *slog.Logger) error {
	// The queue is saved whatever is configured: a copy in the role api
	// saves runs on it whether or not a worker runs them. A saved one
	// keeps the limits an operator gave it.
	if err := w.AddQueue(emailQueue, dbos.QueueConflictNeverUpdate); err != nil {
		return fmt.Errorf("register queue %s: %w", emailQueue, err)
	}

	if err := addRegistrationCleanup(w, services.Registration); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := addSessionCleanup(w, services.Session); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := addTOTPCleanup(w, services.TOTP); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := addEmailVerificationCleanup(w, services.EmailVerification); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := addPasswordResetCleanup(w, services.PasswordReset); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}

	if err := registerRecoveryNotice(w, services.RecoveryNotices, waits, logger); err != nil {
		return err
	}
	if err := registerPasswordResetLink(w, services.PasswordReset, waits.LinkRetries, logger); err != nil {
		return err
	}
	return registerPasswordChangedNotice(w, services.PasswordReset, waits.NoticeRetries, logger)
}

// portableInTx returns the options of an enqueue in tx whose run DBOS saves
// as portable JSON: a failed run's error is then readable in DBOS's tables,
// and DBOS logs no warning about the error's type.
//
// NOTE: DBOS's texts disagree on whether a step's row takes the format too:
// the doc comment of [dbos.WithPortableWorkflow] says it does, and
// https://docs.dbos.dev/explanations/portable-workflows says it does not.
// DBOS v1.10.0 saves it so. If a later DBOS follows that page, a failed
// step logs DBOS's warning again, and TestPasswordResetLinkGivesUp,
// TestPasswordChangedNoticeGivesUp and TestRecoveryNoticeGivesUp fail.
func portableInTx(ctx context.Context, tx pgx.Tx) []dbos.EnqueueOption {
	return append(dbosutil.InTx(ctx, tx), dbos.WithEnqueuePortableWorkflow())
}
