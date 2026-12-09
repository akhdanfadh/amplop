package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"amplop/internal/identity"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/mail"
	"amplop/internal/mail/mailjobs"
	"amplop/internal/mail/messagecontent/s3"
)

// prepareSearchTimeout bounds applying the search index's settings at
// startup, so a Meilisearch that never answers stops the worker with an
// error instead of holding it silent. A change to the settings reindexes
// every message, so it allows far more than a request's 10 seconds. The
// task goes on in Meilisearch, and the worker's next start waits for it
// again.
const prepareSearchTimeout = time.Minute

// nameLockPrefix starts the text of a worker's name lock, keeping it apart
// from amplop's other advisory locks.
const nameLockPrefix = "amplop.worker-name:"

// ErrNameHeld means another copy holds the worker's name, so the worker
// refused to start.
var ErrNameHeld = errors.New("the worker's name is held")

// ErrNameLost means the worker lost its name's lock while running, so it
// stopped: another copy may take the name.
var ErrNameLost = errors.New("lost the database session holding this copy's name")

// nameHeldError is [ErrNameHeld] for the name.
type nameHeldError struct{ name string }

func (e nameHeldError) Error() string {
	return fmt.Sprintf("a copy named %q already runs jobs on this database: stop it, or give this copy its own AMPLOP_WORKER_NAME", e.name)
}

func (e nameHeldError) Unwrap() error {
	return ErrNameHeld
}

// Jobs is how the worker's jobs run: the kit's settings, and how each
// area's jobs wait and retry. [DefaultJobs] returns amplop's values; a
// test shortens them.
type Jobs struct {
	Kit      dbosutil.Settings
	Identity identityjobs.Waits
	Mail     mailjobs.Waits
}

// DefaultJobs returns amplop's settings, waits, and retries.
func DefaultJobs() Jobs {
	return Jobs{Kit: dbosutil.DefaultSettings(), Identity: identityjobs.DefaultWaits(), Mail: mailjobs.DefaultWaits()}
}

// RunWorker runs background work with the settings in cfg until ctx is
// cancelled, waiting and retrying as jobs says. Its services count
// expiries by now, and date what they save and send by it; DBOS's
// schedules, durable sleeps, retries, and run times stay on the real
// clock. Once it runs, it answers health checks on listener, so
// the image's amplop check-health checks it as it checks serve. logger receives
// every line. RunWorker closes listener, also when it fails before
// serving. It returns the first error, joined with any error stopping
// DBOS. It returns an error wrapping [ErrNameHeld] if another copy runs
// under the worker's name, and one wrapping [ErrNameLost] if it stopped
// because it lost the name's lock.
func RunWorker(ctx context.Context, cfg config.Config, jobs Jobs, now func() time.Time, logger *slog.Logger, listener net.Listener) (err error) {
	defer listener.Close() //nolint:errcheck // Serving closes it too; a second Close only reports that.

	// 1. Take the lock on the worker's name first, so a refused copy
	// changes nothing.
	lock, err := postgres.HoldLock(ctx, cfg.DatabaseURL.Reveal(), "amplop name-lock "+cfg.WorkerName, nameLockPrefix+cfg.WorkerName)
	if errors.Is(err, postgres.ErrLockHeld) {
		return nameHeldError{name: cfg.WorkerName}
	}
	if err != nil {
		return fmt.Errorf("take the worker's name: %w", err)
	}
	// Let go last, after the pool, unless DBOS may still run work under
	// the name: then the process keeps it until it exits.
	defer func() {
		if !errors.Is(err, dbosutil.ErrShutdownUnfinished) {
			lock.Release()
		}
	}()

	// A lost lock stops the worker as a signal does: another copy may run
	// its jobs from now on. They stop within 19 s (a ping's 2 + 10, then
	// DBOS's 7), before a vanished machine's lock is freed, after about 35.
	ctx, stop := context.WithCancelCause(ctx)
	// The first cause wins, so a loss after the stop began is not reported.
	defer func() {
		if !errors.Is(context.Cause(ctx), ErrNameLost) {
			return
		}
		// The loss alone when nothing else failed, so a caller can tell
		// it from a joined failure.
		lost := fmt.Errorf("worker %q: %w", cfg.WorkerName, ErrNameLost)
		if err == nil {
			err = lost
			return
		}
		err = errors.Join(err, lost)
	}()
	defer stop(nil)
	go func() {
		select {
		case <-lock.Lost():
			stop(ErrNameLost)
		case <-ctx.Done():
		}
	}()

	// 2. Apply the search index's settings before any job writes to it. The
	// worker does so, not serve: it is the index's writer, and a search
	// index that is down then stops no one signing in.
	index := searchIndex(cfg.Search)
	prepareCtx, cancel := context.WithTimeout(ctx, prepareSearchTimeout)
	err = index.Prepare(prepareCtx)
	cancel()
	if err != nil {
		return err
	}

	// 3. Open the store for message content, creating its bucket if missing.
	// The worker does so, not serve: it writes most content, and a store
	// that is down then stops no one signing in; serve connects without
	// asking.
	content, err := s3.Open(ctx, s3Settings(cfg.S3))
	if err != nil {
		return fmt.Errorf("open object store: %w", err)
	}

	// 4. Open the database and build the services the workflows call. Its
	// connections show as amplop worker and the worker's name, so an operator
	// tells them from serve's and another worker's; DBOS names its own
	// connections after its application name, whatever the URL says. A
	// sync write saves jobs in its transaction, e.g. the deletion of
	// deleted messages' content, through a DBOS client: DBOS refuses a
	// workflow's own context in a caller's transaction. Not ctx: it ends
	// once the stop begins, while running steps still unwind; step 6
	// closes the client after them.
	pool, err := postgres.Open(ctx, cfg.DatabaseURL.Reveal(), "amplop worker "+cfg.WorkerName)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	client, err := dbosutil.NewClient(context.WithoutCancel(ctx), cfg.DatabaseURL.Reveal(), logger)
	if err != nil {
		pool.Close()
		return fmt.Errorf("open DBOS client: %w", err)
	}

	// The public URL names amplop to mail servers.
	sender := smtp.NewSender(cfg.PublicURL.Hostname(), now)
	identityArea := identity.New(pool, client, cfg.Encryption, cfg.PublicURL, cfg.SetupToken, sender, now, logger)
	// Revoking and refreshing send no redirect URI, so the worker's Google
	// client has none.
	mailArea := mail.New(pool, client, cfg.Encryption, googleClient(cfg.Google, "", now), content, index, now, logger)
	w, err := dbosutil.NewWorker(cfg.DatabaseURL.Reveal(), cfg.WorkerName, jobs.Kit, logger)
	if err != nil {
		pool.Close()
		return errors.Join(fmt.Errorf("open DBOS: %w", err), client.Close())
	}
	if err := mountJobs(w, identityArea, mailArea, jobs); err != nil {
		pool.Close()
		return errors.Join(fmt.Errorf("register jobs: %w", err), w.Shutdown(), client.Close())
	}

	// 5. Launch DBOS: it resumes this worker's unfinished runs, then takes
	// queued and scheduled ones. Launch shuts DBOS down itself when it
	// fails.
	if err := w.Launch(); err != nil {
		err = fmt.Errorf("launch DBOS: %w", err)
		// A step DBOS left running may hold a connection, and Close would
		// wait for it; exiting frees it.
		if errors.Is(err, dbosutil.ErrShutdownUnfinished) {
			return err
		}
		pool.Close()
		return errors.Join(err, client.Close())
	}

	// 6. Once step 7 returns, stop DBOS, which leaves unfinished runs
	// pending for the next start, then the client its steps save jobs
	// through.
	defer func() {
		shutdownErr := w.Shutdown()
		// A step DBOS left running may hold a connection, and Close would
		// wait for it; exiting frees it.
		if shutdownErr == nil {
			shutdownErr = client.Close()
			pool.Close()
		}
		err = errors.Join(err, shutdownErr)
	}()

	// 7. Answer health checks until ctx is cancelled.
	return listen(ctx, listener, workerHealth(), logger)
}

// mountJobs adds each area's jobs to w, with the waits in jobs, and
// returns the first area's error.
func mountJobs(w *dbosutil.Worker, identityArea *identity.Area, mailArea *mail.Area, jobs Jobs) error {
	if err := identityArea.MountJobs(w, jobs.Identity); err != nil {
		return err
	}
	return mailArea.MountJobs(w, jobs.Mail)
}

// workerHealth returns a handler answering every request with 200 and no
// body, including the one amplop check-health sends.
func workerHealth() http.Handler {
	// The listener exists only for health checks, so nothing needs routing.
	return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
}

// s3Settings returns the s3 package's settings for the store in cfg.
func s3Settings(cfg config.S3) s3.Settings {
	return s3.Settings{
		Endpoint:        cfg.Endpoint,
		AccessKeyID:     cfg.AccessKeyID,
		SecretAccessKey: cfg.SecretAccessKey.Reveal(),
		Bucket:          cfg.Bucket,
	}
}
