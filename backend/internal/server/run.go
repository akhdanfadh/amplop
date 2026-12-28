// Package server runs amplop: [Run] runs one process, a copy, in a role,
// which answers the API and serves the web app, runs background work, or
// does both. [RecoverAdmin] runs amplop recover-admin on a console it is
// handed, and [ClearLimits] runs amplop clear-limits.
//
// DESIGN: Run takes its settings, clock, logger, and listener as values,
// and amplop's code under it reads the process's environment only to
// refuse DBOS's own DBOS__APPVERSION and DBOS__VMID, so a test can start
// a copy on its own database with its own clock, and start several in one
// process. Libraries still read their own variables, e.g. Gin's GIN_MODE
// and the DBOS SDK's DBOS__ ones.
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
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/httpapi"
	"amplop/internal/infra/outbound"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/infra/webapp"
	"amplop/internal/mail"
	"amplop/internal/mail/mailapi"
	"amplop/internal/mail/messagecontent/folder"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search/meilisearch"
)

// nameLockPrefix starts the text of a copy's name lock, keeping it apart
// from amplop's other advisory locks.
const nameLockPrefix = "amplop.worker-name:"

// dbosClientSuffix ends the name a copy's DBOS client's connections show
// under, after the copy's own pool's, e.g. "amplop api dbos client".
const dbosClientSuffix = " dbos client"

// dbosWorkerSuffix ends the name a copy's DBOS worker's connections show
// under, after the copy's own pool's, e.g. "amplop all worker dbos worker".
const dbosWorkerSuffix = " dbos worker"

// ErrNameHeld means another copy holds the copy's name, so the copy
// refused to start.
var ErrNameHeld = errors.New("the copy's name is held")

// ErrNameLost means the copy lost its name's lock while running, so it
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

// Run runs a copy of amplop in the role cfg names until ctx is cancelled.
// The roles all and api answer the API and serve the web app on listener;
// all and worker run background work, waiting and retrying as jobs says;
// worker answers only health checks on listener. The services and httpapi
// count expiries and limits by now, and date what they save and send by
// it; durations, network deadlines, and DBOS's schedules, durable sleeps,
// retries, and run times stay on the real clock. logger receives every
// service's lines and one per request. Run closes listener, also when it
// fails before serving. It returns the first error, joined with any error
// stopping DBOS or its client. On a database this release may not run on,
// that is [postgres.Open]'s, and the copy has changed nothing. A copy that
// runs background work returns an error wrapping [ErrNameHeld] if another
// copy runs under its name, and one wrapping [ErrNameLost] if it stopped
// because it lost the name's lock.
func Run(ctx context.Context, cfg config.Config, jobs Jobs, now func() time.Time, logger *slog.Logger, listener net.Listener) (err error) {
	defer listener.Close() //nolint:errcheck // Serving closes it too; a second Close only reports that.

	if !runsJobs(cfg.Role) {
		return runCopy(ctx, cfg, jobs, now, logger, listener)
	}

	// 1. Take the lock on the copy's name first, so a refused copy changes
	// nothing.
	lock, err := postgres.HoldLock(ctx, cfg.Database, "amplop name-lock "+cfg.WorkerName, nameLockPrefix+cfg.WorkerName)
	if errors.Is(err, postgres.ErrLockHeld) {
		return nameHeldError{name: cfg.WorkerName}
	}
	if err != nil {
		return fmt.Errorf("take the copy's name: %w", err)
	}
	// Let go last, after the pool, unless DBOS may still run work under
	// the name: then the process keeps it until it exits.
	defer func() {
		if !errors.Is(err, dbosutil.ErrShutdownUnfinished) {
			lock.Release()
		}
	}()

	// A lost lock stops the copy as a signal does: another copy may run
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
		lost := fmt.Errorf("copy %q: %w", cfg.WorkerName, ErrNameLost)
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

	return runCopy(ctx, cfg, jobs, now, logger, listener)
}

// runCopy runs steps 2 to 7 of a copy's start, after [Run] took step 1,
// the name's lock, then serves as [Run] says. It returns the first error,
// joined with any error stopping DBOS or its client.
func runCopy(ctx context.Context, cfg config.Config, jobs Jobs, now func() time.Time, logger *slog.Logger, listener net.Listener) (err error) {
	// 2. Open the database and the DBOS client on it. Each refuses a database
	// this release may not run on, before step 3 changes the content folder
	// and step 4 the search index. The pool's connections show under
	// [poolName], so an operator tells copies apart.
	pool, err := postgres.Open(ctx, cfg.Database, poolName(cfg))
	if err != nil {
		return err
	}
	// Not ctx: it ends once the stop begins, while requests drain and
	// running steps unwind; the client closes after them.
	client, err := dbosutil.NewClient(context.WithoutCancel(ctx), cfg.Database, poolName(cfg)+dbosClientSuffix, logger)
	if err != nil {
		pool.Close()
		return err
	}
	defer func() {
		// A step DBOS left running may hold a connection, and Close would
		// wait for it; exiting frees it.
		if errors.Is(err, dbosutil.ErrShutdownUnfinished) {
			return
		}
		err = errors.Join(err, client.Close())
		pool.Close()
	}()

	// 3. Open the content folder, before the copy serves: an operator must
	// mend a folder amplop can't write, e.g. another user's, while a start
	// is what they watch, not when a member opens a message.
	content, err := folder.Open(ctx, cfg.ContentFolder, now, logger)
	if err != nil {
		return fmt.Errorf("AMPLOP_CONTENT_FOLDER: %w", err)
	}

	// 4. Begin sending the search index's settings, ahead of the jobs that
	// write to it (step 6). A copy that runs jobs, the index's main writer,
	// applies them in the background. A copy in the role api does not ask
	// the index until a member searches. So a dead index keeps no one from
	// signing in.
	index := searchIndex(cfg.Search)
	if runsJobs(cfg.Role) {
		stopSettings := applySearchSettings(ctx, index, jobs, logger)
		defer stopSettings()
	}

	// Build both areas.
	// The public URL names amplop to mail servers.
	identityArea := identity.New(pool, client, cfg.Encryption, cfg.HashMemory, cfg.PublicURL, cfg.SetupToken,
		systemEmailSender(cfg.PublicURL.Hostname(), now, logger), now, logger)
	// One Google client for the API and the jobs: revoking and refreshing
	// send no redirect URI.
	mailArea := mail.New(pool, client, cfg.Encryption,
		googleClient(cfg.Google, mailapi.GoogleCallbackURL(cfg.PublicURL), now),
		content, index, now, logger)

	// 5. Look for missing content before step 6 starts the jobs: one may
	// save content at once, and the folder would no longer look empty.
	if err := warnContentMissing(ctx, mailArea, cfg.ContentFolder, logger); err != nil {
		return err
	}

	// 6. Launch DBOS after step 4 began sending the settings, so they
	// usually queue before a job's first write: Meilisearch applies tasks
	// in the order it received them. A write that comes first is safe, as
	// [meilisearch.Index.Upsert] sends the settings before its documents.
	var runner *dbosutil.Worker
	if runsJobs(cfg.Role) {
		attempts := func(ctx context.Context) (int, bool, error) {
			return attemptstore.DeleteExpired(ctx, pool, now())
		}
		runner, err = startJobs(cfg, jobs, identityArea, mailArea, attempts, logger)
		if err != nil {
			return err
		}
	}

	// 7. Wire the runner's stop before building the handler, so a build
	// that fails still stops DBOS. The runner stops while requests drain,
	// not after them; backend/README.md, "Timeouts and shutdown", gives the
	// whole stop.
	serveCtx, endServe := context.WithCancel(ctx)
	stopped := stopJobs(serveCtx, runner)
	defer func() {
		endServe()
		err = errors.Join(err, <-stopped)
	}()

	// Build what the copy answers.
	answer, err := roleHandler(ctx, cfg, identityArea, mailArea, now, logger)
	if err != nil {
		return err
	}

	// Serve until ctx is cancelled.
	return listen(serveCtx, listener, answer, logger)
}

// warnContentMissing logs a warning if dir, the content folder, holds
// nothing while the database names content: its disk may not be mounted, or
// the folder was moved. It returns an error if the database can't be asked.
//
// DESIGN: it does not stop the start, since a restore without the content
// looks the same, and what the folder holds can be fetched again
// (messagecontent.Store's comment).
func warnContentMissing(ctx context.Context, mailArea *mail.Area, dir string, logger *slog.Logger) error {
	missing, err := mailArea.ContentMissing(ctx)
	if err != nil {
		return fmt.Errorf("check for missing message content: %w", err)
	}
	if missing {
		logger.WarnContext(ctx, "the content folder is empty, but the database names content in it; check that its disk is mounted", "folder", dir)
	}
	return nil
}

// roleHandler returns what a copy in cfg's role answers over HTTP: the API
// built from both areas and the web app this build has, or, in the role
// worker, the kit's health check alone, answering 404 on every other
// path. It warns when setup is done but its token is still configured. It
// returns an error if the setup state cannot be read, the trusted proxies
// are unusable, or the web app cannot be loaded.
func roleHandler(ctx context.Context, cfg config.Config, identityArea *identity.Area, mailArea *mail.Area, now func() time.Time, logger *slog.Logger) (http.Handler, error) {
	options := httpapi.Options{Now: now, RequestTimeout: cfg.RequestTimeout}
	if cfg.Role == config.RoleWorker {
		// Nothing to describe, and no session to check.
		options.WithoutDocs = true
		return httpapi.New(logger, nil, options).Handler(), nil
	}

	if !cfg.SetupToken.IsZero() {
		done, err := identityArea.SetupDone(ctx)
		if err != nil {
			return nil, fmt.Errorf("check setup status: %w", err)
		}
		if done {
			logger.WarnContext(ctx, "setup is complete; remove AMPLOP_SETUP_TOKEN from configuration")
		}
	}

	api := newAPI(logger, identityArea, mailArea, options)
	if err := api.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		return nil, fmt.Errorf("configure trusted proxies: %w", err)
	}

	build, err := webapp.Load(webapp.Files())
	switch {
	case errors.Is(err, webapp.ErrNoBuild):
		logger.WarnContext(ctx, "this build has no web app; paths outside /api answer 404")
	case err != nil:
		return nil, fmt.Errorf("load web app: %w", err)
	default:
		api.ServeWebApp(build)
	}
	return api.Handler(), nil
}

// runsJobs reports whether a copy in role runs background work.
func runsJobs(role config.Role) bool {
	return role != config.RoleAPI
}

// poolName returns the name the copy's own database connections show
// under in pg_stat_activity: amplop and the role, then the name for a copy
// that runs background work, e.g. "amplop api" or "amplop all worker".
func poolName(cfg config.Config) string {
	name := "amplop " + string(cfg.Role)
	if runsJobs(cfg.Role) {
		name += " " + cfg.WorkerName
	}
	return name
}

// googleClient returns the Google client for settings, one without
// credentials when there are none. It sends members back to redirectURL
// after a connect, and counts tokens' lifetimes by now.
func googleClient(settings *config.Google, redirectURL string, now func() time.Time) *google.Client {
	// Without credentials the client reports itself not configured, and
	// connected accounts then offer no Gmail. A nil client stored in a
	// feature's interface would pass a nil check and fail at its first call.
	if settings == nil {
		return google.New(google.Settings{}, now)
	}
	return google.New(google.Settings{
		ClientID:     settings.ClientID,
		ClientSecret: settings.ClientSecret,
		RedirectURL:  redirectURL,
		BaseURL:      settings.BaseURL,
	}, now)
}

// searchIndex returns the search index in cfg, without asking it.
func searchIndex(cfg config.Search) *meilisearch.Index {
	return meilisearch.New(meilisearch.Settings{URL: cfg.URL, Key: cfg.Key, IndexPrefix: cfg.IndexPrefix})
}

// systemEmailSender returns system email's sender, which names itself host to
// mail servers and dates each message by now. An administrator chooses its
// server in the app, so it connects under the guard's floor rule.
func systemEmailSender(host string, now func() time.Time, logger *slog.Logger) *smtp.Sender {
	return smtp.NewSender(host, outbound.NewFloorDial(logger), now)
}
