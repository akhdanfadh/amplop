// Package server runs amplop: [Run] runs one process, a copy, in a role,
// which answers the API and serves the web app, runs background work, or
// does both. [Migrate] updates the database, for a copy's start and for amplop
// migrate. [RecordRestore] runs amplop record-restore, [StartMaintenance] amplop
// start-maintenance, [EndMaintenance] amplop end-maintenance, [RecoverAdmin]
// amplop recover-admin on a console it is handed, and [ClearLimits] amplop
// clear-limits.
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
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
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

// ErrLockLost means the copy lost, while running, the lock on its name or the
// copy lock, so it stopped: another copy may take the name, or the database may
// have been replaced under it.
var ErrLockLost = errors.New("lost the database session holding a lock of this copy")

// nameHeldError is [ErrNameHeld] for the name.
type nameHeldError struct{ name string }

func (e nameHeldError) Error() string {
	return fmt.Sprintf("a copy named %q already runs jobs on this database: stop it, or give this copy its own AMPLOP_WORKER_NAME", e.name)
}

func (e nameHeldError) Unwrap() error {
	return ErrNameHeld
}

// Run runs a copy of amplop in the role cfg names until ctx is cancelled,
// and for the stop delay after it. The roles all and api answer the API and
// serve the web app on listener; all and worker run background work, waiting
// and retrying as jobs says; worker answers only the two health checks on
// listener. The services and httpapi count expiries and limits by now, and
// date what they save and send by it; durations, network deadlines, and
// DBOS's schedules, durable sleeps, retries, and run times stay on the real
// clock. logger receives every service's lines and the request lines of
// httpapi's request log. Run closes listener, also when it fails before
// serving. It returns the first error, joined with any error stopping DBOS
// or its client. On a database this release may not run on, that is
// [Migrate]'s or [postgres.Open]'s, and the copy has changed nothing. It
// returns nil when ctx is cancelled before the copy is ready, unless DBOS
// may have left work running or the server failed to stop. It returns an
// error wrapping [ErrLockLost] if the copy stopped because it lost a lock it
// holds: the copy lock, or for a copy that runs background work the one on
// its name. Such a copy returns one wrapping [ErrNameHeld] if another copy
// runs under its name.
func Run(ctx context.Context, cfg config.Config, jobs Jobs, now func() time.Time, logger *slog.Logger, listener net.Listener) error {
	return run(ctx, cfg, jobs, now, logger, listener, webapp.Files())
}

// run is [Run] with files, which hold the web app, if there is one.
func run(ctx context.Context, cfg config.Config, jobs Jobs, now func() time.Time, logger *slog.Logger, listener net.Listener, files fs.FS) (err error) {
	defer listener.Close() //nolint:errcheck // Serving closes it too; a second Close only reports that.

	// 1. Answer first, so an operator's tools can tell a copy that updates
	// the database from a dead one.
	build, err := loadWebApp(ctx, files, cfg.Role, logger)
	if err != nil {
		return err
	}
	s, work := startServing(ctx, listener, notReady(cfg.Role, build, now, logger), logger)
	defer func() {
		served := s.stop()
		if cutShort, attrs := startCutShort(context.Cause(work), err); cutShort {
			logger.LogAttrs(ctx, slog.LevelInfo, "stopped before amplop was ready", attrs...)
			err = nil
		}
		if served != nil {
			err = errors.Join(err, served)
		}
	}()

	defer func() {
		if !errors.Is(context.Cause(work), ErrLockLost) {
			return
		}
		// The loss alone when nothing else failed, so a caller can tell
		// it from a joined failure.
		lost := fmt.Errorf("copy %q: %w", poolName(cfg), ErrLockLost)
		if err == nil {
			err = lost
			return
		}
		err = errors.Join(err, lost)
	}()

	if !runsJobs(cfg.Role) {
		return runCopy(work, cfg, jobs, now, logger, build, s)
	}

	// 2. Take the lock on the copy's name before the database is updated, so a
	// refused copy changes nothing.
	lock, err := postgres.HoldLock(work, cfg.Database, "amplop name-lock "+cfg.WorkerName, nameLockPrefix+cfg.WorkerName)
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

	stopWhenLost(work, s, lock)

	return runCopy(work, cfg, jobs, now, logger, build, s)
}

// stopWhenLost ends the work of s with [ErrLockLost] once lock is lost, until
// work ends.
//
// DESIGN: the copy stops at once, without the stop delay. Once its name's lock
// is lost, another copy may run its jobs. Once the copy lock is, the database
// may have been replaced under it, and a restore could begin that does not see
// this copy. The jobs stop within 20 s (a ping's 2 + 10,
// [Jobs.LaunchWait]'s 1 while DBOS still launches, then DBOS's 7), before a
// vanished machine's lock is freed, after about 35. The first cause wins, so a
// loss after the work began to stop is not reported. One during the stop delay
// is: the jobs still ran.
func stopWhenLost(work context.Context, s *serving, lock *postgres.HeldLock) {
	go func() {
		select {
		case <-lock.Lost():
			s.end(ErrLockLost)
		case <-work.Done():
		}
	}()
}

// startCutShort reports whether a copy whose work ended with cause, and whose
// start returned err, only did what a stop asked of it before it was ready,
// which is no failure. If so, it also returns the attributes of the line that
// says so: err, if the start returned one. Work DBOS may have left running is a
// failure, however the copy stopped.
func startCutShort(cause, err error) (bool, []slog.Attr) {
	if !errors.Is(cause, errStoppedEarly) || errors.Is(err, dbosutil.ErrShutdownUnfinished) {
		return false, nil
	}
	if err == nil {
		return true, nil
	}
	return true, []slog.Attr{slog.Any("err", err)}
}

// runCopy runs steps 3 to 10 of a copy's start, after [Run] took steps 1 and
// 2, then serves on s as [Run] says, with build, the web app, if the copy has
// one. ctx is the work's, from [startServing]. It returns the first error,
// joined with any error stopping DBOS or its client.
func runCopy(ctx context.Context, cfg config.Config, jobs Jobs, now func() time.Time, logger *slog.Logger, build *webapp.Build, s *serving) (err error) {
	// 3. Update the database before step 5 opens it, which refuses one that
	// is not updated. After the name's lock, so a refused copy updates nothing.
	// Migrate names a file only once all are applied, so say first what the
	// copy is doing.
	//
	// NOTE: a stop can cut off an index DBOS builds outside a transaction and
	// leave it invalid. DBOS drops it and builds it again at the next start
	// (v1.11.0, RunMigrations), which it does not document.
	logger.InfoContext(ctx, "updating the database")
	if err := Migrate(ctx, cfg.Database, logger); err != nil {
		return err
	}

	// 4. Take the copy lock, which says that this copy runs. After the update,
	// which refuses a restored database while a copy runs, this one included.
	// Before step 5 opens the database: a copy that opened it first could use it
	// unseen while another start prepares it. Let go last, as the name's lock is.
	copyLock, err := postgres.HoldCopyLock(ctx, cfg.Database, poolName(cfg))
	if err != nil {
		return err
	}
	defer func() {
		if !errors.Is(err, dbosutil.ErrShutdownUnfinished) {
			copyLock.Release()
		}
	}()
	stopWhenLost(ctx, s, copyLock)

	// 5. Open the database and the DBOS client on it. Each refuses a database
	// this release may not run on, before step 6 changes the content folder
	// and step 7 the search index. The pool's connections show under
	// [poolName], so an operator tells copies apart.
	pool, err := postgres.Open(ctx, cfg.Database, poolName(cfg))
	if err != nil {
		return err
	}
	// ctx's end stops only the opening, so requests that drain and steps that
	// unwind can still use the client, which closes after them.
	client, err := dbosutil.NewClient(ctx, cfg.Database, poolName(cfg)+dbosClientSuffix, logger)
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

	// 6. Open the content folder, before the copy serves: an operator must
	// mend a folder amplop can't write, e.g. another user's, while a start
	// is what they watch, not when a member opens a message.
	content, err := folder.Open(ctx, cfg.ContentFolder, now, logger)
	if err != nil {
		return fmt.Errorf("AMPLOP_CONTENT_FOLDER: %w", err)
	}

	// 7. Begin sending the search index's settings, ahead of the jobs that
	// write to it (step 9). A copy that runs jobs, the index's main writer,
	// applies them in the background. A copy in the role api does not ask
	// the index until a member searches. So a dead index keeps no one from
	// signing in.
	index := searchIndex(cfg.Search)
	// Deferred here, it runs after the stops of the settings' sending, the
	// jobs, and the requests. Unlike the DBOS client and the pool, it needs no
	// exception for a step DBOS left running, as it neither waits for a call
	// nor ends one.
	defer index.Close()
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

	// 8. Check the keys and the content before step 9 starts the jobs: with
	// a key missing, one would give up work that adding the key later does
	// not bring back, e.g. an email that is due. One may also save content
	// at once, and the folder would no longer look empty.
	if err := checkSecrets(ctx, cfg, identityArea, mailArea, logger); err != nil {
		return err
	}
	// Only after the check: a start it refuses leaves system email as it is,
	// since the missing key may still be added.
	if err := identityArea.MarkEmailUntestedIfUnreadable(ctx); err != nil {
		return fmt.Errorf("mark unreadable system email: %w", err)
	}
	if err := warnContentMissing(ctx, mailArea, cfg.ContentFolder, logger); err != nil {
		return err
	}

	// 9. Launch DBOS after step 7 began sending the settings, so they
	// usually queue before a job's first write: Meilisearch applies tasks
	// in the order it received them. A write that comes first is safe, as
	// [meilisearch.Index.Upsert] sends the settings before its documents.
	var runner *dbosutil.Worker
	if runsJobs(cfg.Role) {
		attempts := func(ctx context.Context) (int, bool, error) {
			return attemptstore.DeleteExpired(ctx, pool, now())
		}
		runner, err = startJobs(ctx, cfg, jobs, identityArea, mailArea, attempts, logger)
		if err != nil {
			return err
		}
	}

	// 10. Wire the runner's stop before building the handler, so a build
	// that fails still stops DBOS. The runner stops while requests drain,
	// not after them; backend/README.md, "Timeouts and shutdown", gives the
	// whole stop.
	stopped := stopJobs(ctx, runner)
	defer func() {
		s.end(nil)
		err = errors.Join(err, <-stopped)
	}()

	// Build what the copy answers.
	api, err := roleHandler(ctx, cfg, identityArea, mailArea, build, now, logger)
	if err != nil {
		return err
	}

	// Serve until a stop is asked for. No proxy sends a copy in the role
	// worker requests, so a delay would only keep its replacement waiting.
	delay := cfg.StopDelay
	if cfg.Role == config.RoleWorker {
		delay = 0
	}
	s.untilStopped(api, delay)
	return nil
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

// checkSecrets opens the stored secrets of both areas with cfg's keys, and
// logs what each key opened. It returns an error that names each key a secret
// needs and the list lacks, unless cfg.LostKeyIDs names it, or if the database
// can't be asked. It logs a warning for secrets that stay closed under a lost
// key or under their own, and for a key named as lost that is in the list or
// that no secret needs any more.
//
// DESIGN: a missing key stops the start, since the operator who can add it
// has almost always just changed the settings or the database. Only the
// operator knows that a key is lost for good, so a setting says it, by the
// key's ID: a plain yes would also hide the next key dropped by mistake. What
// can appear or end with nobody at the server, a damaged secret or a lost key
// no longer needed, only warns. So does a key both listed and named as lost:
// the list wins, since a key that was found must not keep the site down.
func checkSecrets(ctx context.Context, cfg config.Config, identityArea *identity.Area, mailArea *mail.Area, logger *slog.Logger) error {
	stored, err := identityArea.StoredSecrets(ctx)
	if err != nil {
		return fmt.Errorf("check the stored secrets: %w", err)
	}
	mailSecrets, err := mailArea.StoredSecrets(ctx)
	if err != nil {
		return fmt.Errorf("check the stored secrets: %w", err)
	}

	var missing, missingIDs, listedIDs, lostIDs []string
	for _, check := range cfg.Encryption.Check(append(stored, mailSecrets...)) {
		listed := check.ListPosition > 0
		if listed {
			listedIDs = append(listedIDs, check.KeyID)
			logger.InfoContext(ctx, "stored secrets opened", "key_id", check.KeyID, "list_position", check.ListPosition, "secrets", check.Opened.String())
		}
		switch {
		case len(check.Unopened) == 0:
		case listed:
			logger.WarnContext(ctx, "some stored secrets cannot be opened: their key is in AMPLOP_ENCRYPTION_KEYS, so they were changed or damaged in the database",
				"key_id", check.KeyID, "secrets", check.Unopened.String())
		case slices.Contains(cfg.LostKeyIDs, check.KeyID):
			lostIDs = append(lostIDs, check.KeyID)
			logger.WarnContext(ctx, "some stored secrets cannot be opened: AMPLOP_LOST_KEY_IDS names their key as lost",
				"key_id", check.KeyID, "secrets", check.Unopened.String())
		default:
			missingIDs = append(missingIDs, check.KeyID)
			missing = append(missing, fmt.Sprintf("%s (%s)", check.KeyID, check.Unopened))
		}
	}
	if len(missing) > 0 {
		return missingKeysError(missing, append(lostIDs, missingIDs...))
	}

	for _, id := range cfg.LostKeyIDs {
		switch {
		case slices.Contains(listedIDs, id):
			logger.WarnContext(ctx, "this key for stored secrets is in AMPLOP_ENCRYPTION_KEYS, so it is not lost; remove its ID from AMPLOP_LOST_KEY_IDS", "key_id", id)
		case !slices.Contains(lostIDs, id):
			logger.WarnContext(ctx, "no stored secrets need this lost key any more; remove it from AMPLOP_LOST_KEY_IDS", "key_id", id)
		}
	}
	return nil
}

// missingKeysError is [checkSecrets]'s error for missing, each missing key's
// ID with what it holds. It gives AMPLOP_LOST_KEY_IDS as it must be if they
// are all lost, lost, which holds the IDs already named and still needed too.
func missingKeysError(missing, lost []string) error {
	setting := "AMPLOP_LOST_KEY_IDS=" + strings.Join(lost, ",")
	if len(missing) == 1 {
		return fmt.Errorf("AMPLOP_ENCRYPTION_KEYS lacks a key that stored secrets need: %s. Add the key to the end of the list. If it is lost for good, set %s", missing[0], setting)
	}
	return fmt.Errorf("AMPLOP_ENCRYPTION_KEYS lacks %d keys that stored secrets need: %s. Add them to the end of the list. If they are all lost for good, set %s", len(missing), strings.Join(missing, "; "), setting)
}

// loadWebApp returns the web app files holds, or nil in the role worker,
// which serves none, and for files without one, with a warning to logger.
// It returns an error if the web app cannot be loaded.
func loadWebApp(ctx context.Context, files fs.FS, role config.Role, logger *slog.Logger) (*webapp.Build, error) {
	if role == config.RoleWorker {
		return nil, nil
	}
	build, err := webapp.Load(files)
	switch {
	case errors.Is(err, webapp.ErrNoBuild):
		logger.WarnContext(ctx, "this build has no web app; paths outside /api answer 404")
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("load web app: %w", err)
	}
	return build, nil
}

// notReady returns what a copy in role answers over HTTP until it is ready:
// the kit's health checks, 503 updating on every other path under /api
// unless the role is worker, and build, if the copy has a web app.
func notReady(role config.Role, build *webapp.Build, now func() time.Time, logger *slog.Logger) http.Handler {
	api := httpapi.New(logger, nil, httpapi.Options{Now: now, Updating: true, HealthOnly: role == config.RoleWorker})
	if build != nil {
		api.ServeWebApp(build)
	}
	return api.Handler()
}

// roleHandler returns what a ready copy in cfg's role answers over HTTP: the
// API built from both areas and build, the web app, if the copy has one, or,
// in the role worker, the kit's health checks alone, answering 404 on every
// other path. It warns when setup is done but its token is still configured.
// It returns an error if the setup state cannot be read or the trusted
// proxies are unusable.
func roleHandler(ctx context.Context, cfg config.Config, identityArea *identity.Area, mailArea *mail.Area, build *webapp.Build, now func() time.Time, logger *slog.Logger) (*httpapi.API, error) {
	options := httpapi.Options{Now: now, RequestTimeout: cfg.RequestTimeout}
	if cfg.Role == config.RoleWorker {
		// Nothing to describe, and no session to check.
		options.HealthOnly = true
		return httpapi.New(logger, nil, options), nil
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
	if build != nil {
		api.ServeWebApp(build)
	}
	return api, nil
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
