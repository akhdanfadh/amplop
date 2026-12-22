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

	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/session"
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
	EmailVerification           *emailverification.Service
	Registration                *registration.Service
	Session                     *session.Service
	PasswordResetCleanup        expired
	PasswordResetAttemptCleanup expired
	RecoveryNotices             *recovery.Service
	PasswordResetLinks          passwordResetLinks
	PasswordChangedNotices      passwordChangedNotices
}

// expired deletes one bounded batch of a feature's expired rows, e.g.
// passwordreset.Cleanup.
type expired interface {
	// DeleteExpired returns how many rows it deleted and whether more may
	// remain.
	DeleteExpired(ctx context.Context) (int, bool, error)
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
	if err := addEmailVerificationCleanup(w, services.EmailVerification); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := addResetAttemptCleanup(w, services.PasswordResetAttemptCleanup); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}
	if err := addResetLinkCleanup(w, services.PasswordResetCleanup); err != nil {
		return fmt.Errorf("schedule cleanup: %w", err)
	}

	if err := registerRecoveryNotice(w, services.RecoveryNotices, waits, logger); err != nil {
		return err
	}
	if err := registerPasswordResetLink(w, services.PasswordResetLinks, waits.LinkRetries, logger); err != nil {
		return err
	}
	return registerPasswordChangedNotice(w, services.PasswordChangedNotices, waits.NoticeRetries, logger)
}
