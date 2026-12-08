package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailjobs"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/s3"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search"
	"amplop/internal/mail/search/meilisearch"
)

// backgroundSendTimeout bounds one email the worker sends. No request
// waits for it, so a slow server gets time to answer the message, which
// makes a send cut short there, and so possibly sent twice, rarer: RFC 5321
// section 4.5.3.2.6 gives a server up to 10 minutes for that answer.
const backgroundSendTimeout = 5 * time.Minute

// prepareSearchTimeout bounds applying the search index's settings at
// startup, so a Meilisearch that never answers stops the worker with an
// error instead of holding it silent. A change to the settings reindexes
// every message, so it allows far more than a request's 10 seconds. The
// task goes on in Meilisearch, and the worker's next start waits for it
// again.
const prepareSearchTimeout = time.Minute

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
// the image's amplop health checks it as it checks serve. logger receives
// every line. RunWorker closes listener, also when it fails before
// serving. It returns the first error, joined with any error stopping
// DBOS.
func RunWorker(ctx context.Context, cfg config.Config, jobs Jobs, now func() time.Time, logger *slog.Logger, listener net.Listener) (err error) {
	defer listener.Close() //nolint:errcheck // Serving closes it too; a second Close only reports that.

	// 1. Apply the search index's settings before any job writes to it. The
	// worker does so, not serve: it is the index's writer, and a search
	// index that is down then stops no one signing in.
	index := meilisearch.New(cfg.Search.URL, cfg.Search.Key.Reveal(), cfg.Search.IndexPrefix)
	prepareCtx, cancel := context.WithTimeout(ctx, prepareSearchTimeout)
	err = index.Prepare(prepareCtx)
	cancel()
	if err != nil {
		return err
	}

	// 2. Open the store for message content, creating its bucket if missing.
	// The worker does so, not serve: it writes most content, and a store
	// that is down then stops no one signing in; serve connects without
	// asking.
	content, err := s3.Open(ctx, s3Settings(cfg.S3))
	if err != nil {
		return fmt.Errorf("open object store: %w", err)
	}

	// 3. Open the database and build the services the workflows call. Its
	// connections show as amplop worker and the worker's ID, so an operator
	// tells them from serve's and another worker's; DBOS names its own
	// connections after its application name, whatever the URL says. A
	// sync write saves jobs in its transaction, e.g. the deletion of
	// deleted messages' content, through a DBOS client: DBOS refuses a
	// workflow's own context in a caller's transaction. Not ctx: it ends
	// at the shutdown signal, while running steps still unwind; step 5
	// closes the client after them.
	pool, err := postgres.Open(ctx, cfg.DatabaseURL.Reveal(), "amplop worker "+cfg.WorkerID)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	client, err := dbosutil.NewClient(context.WithoutCancel(ctx), cfg.DatabaseURL.Reveal(), logger)
	if err != nil {
		pool.Close()
		return fmt.Errorf("open DBOS client: %w", err)
	}
	mailJobs := mailjobs.NewClient(client)
	identityDB, mailDB := identitystore.New(pool, identityjobs.NewClient(client)), mailstore.New(pool, mailJobs)

	// The mailer decrypts the saved SMTP password, and the public URL starts
	// the notices' links and names amplop to mail servers.
	sender := smtp.NewSender(cfg.PublicURL.Hostname(), now).WithTimeout(backgroundSendTimeout)
	mailer := systememail.NewMailer(identityDB, cfg.Encryption, sender, logger)
	identityServices := identityjobs.Services{
		EmailVerificationCleanup:    emailverification.NewCleanup(identityDB, now),
		RegistrationCleanup:         registration.NewCleanup(identityDB, now),
		PasswordResetCleanup:        passwordreset.NewCleanup(identityDB, now),
		PasswordResetAttemptCleanup: passwordreset.NewAttemptCleanup(identityDB, now),
		RecoveryNotices:             recovery.NewNotices(identityDB, mailer, cfg.PublicURL),
		PasswordResetLinks:          passwordreset.NewLinks(identityDB, mailer, cfg.PublicURL, now),
		PasswordChangedNotices:      passwordreset.NewNotices(identityDB, mailer, cfg.PublicURL),
	}
	mailServices := mailjobs.Services{
		ConnectStateCleanup:   connectedaccount.NewStateCleanup(mailDB, now),
		MessageContent:        content,
		MessageContentCleanup: messagecontent.NewCleanup(content, mailDB, now),
	}
	indexer := search.NewIndexer(index, mailDB, messagecontent.NewTexts(content, mailDB))
	mailServices.SearchIndex = indexer
	mailServices.SearchRebuild = search.NewRebuild(index, mailDB, indexer)
	if cfg.Google != nil {
		// Only when configured, so the interface stays nil: removals saved
		// while a client was configured then wait for one. Revoking and
		// refreshing send no redirect URI, so the worker's client has none.
		client := google.New(google.Settings{
			ClientID:     cfg.Google.ClientID,
			ClientSecret: cfg.Google.ClientSecret.Reveal(),
			BaseURL:      cfg.Google.BaseURL,
		}, now)
		mailServices.AccountRemovals = connectedaccount.NewRemovals(mailDB, cfg.Encryption, client)
		access := connectedaccount.NewAccess(mailDB, cfg.Encryption, client, now)
		mailServices.OutgoingMessages = outgoingmessage.NewSending(mailDB, access, client, now)
		mailServices.FullSyncs = mailsync.NewFullSync(mailDB, client, access, now)
		mailServices.Polls = mailsync.NewPoll(mailDB, client, access, now)
		mailServices.SyncSchedule = mailsync.NewSchedule(mailDB, client, access, now)
		mailServices.MessageBodies = messagecontent.NewFetcher(messagecontent.NewContents(content, mailDB), mailDB, client, access, now, logger)
	}
	w, err := dbosutil.NewWorker(cfg.DatabaseURL.Reveal(), cfg.WorkerID, jobs.Kit, logger)
	if err != nil {
		pool.Close()
		return errors.Join(fmt.Errorf("open DBOS: %w", err), client.Close())
	}
	if err := registerJobs(w, identityServices, mailServices, jobs, logger); err != nil {
		pool.Close()
		return errors.Join(fmt.Errorf("register jobs: %w", err), w.Shutdown(), client.Close())
	}

	// 4. Launch DBOS: it resumes this worker's unfinished runs, then takes
	// queued and scheduled ones. Launch shuts DBOS down itself when it
	// fails.
	if err := w.Launch(); err != nil {
		pool.Close()
		return errors.Join(fmt.Errorf("launch DBOS: %w", err), client.Close())
	}

	// 5. Once step 6 returns, stop DBOS, which leaves unfinished runs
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

	// 6. Answer health checks until ctx is cancelled.
	return listen(ctx, listener, workerHealth(), logger)
}

// registerJobs registers each area's jobs on w, with services and the
// waits in jobs, logging to logger, and returns the first area's error.
func registerJobs(w *dbosutil.Worker, identity identityjobs.Services, mail mailjobs.Services, jobs Jobs, logger *slog.Logger) error {
	if err := identityjobs.Register(w, identity, jobs.Identity, logger); err != nil {
		return err
	}
	return mailjobs.Register(w, mail, jobs.Mail, logger)
}

// workerHealth returns a handler answering every request with 200 and no
// body, including the one amplop health sends.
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
