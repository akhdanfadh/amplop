package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"amplop/internal/account"
	"amplop/internal/config"
	"amplop/internal/connectedaccount"
	"amplop/internal/dbos"
	"amplop/internal/emailverification"
	"amplop/internal/google"
	"amplop/internal/mailsync"
	"amplop/internal/meilisearch"
	"amplop/internal/messagecontent"
	"amplop/internal/outgoingmessage"
	"amplop/internal/passwordreset"
	"amplop/internal/registration"
	"amplop/internal/repository/postgres"
	"amplop/internal/s3"
	"amplop/internal/search"
	"amplop/internal/smtp"
	"amplop/internal/systememail"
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

// worker runs background work with the settings serve reads until ctx is
// cancelled. Once it runs, it answers health checks on AMPLOP_HTTP_ADDR, so
// the image's amplop health checks it as it checks serve. It returns the
// first error, joined with any error stopping DBOS.
func worker(ctx context.Context, logger *slog.Logger) (err error) {
	// 1. Read the settings, failing before anything starts.
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	// 2. Count time in UTC. DBOS names each scheduled run after its time in
	// the process's local zone, offset included, so workers in different zones would name one
	// hour's run twice and run it twice. Every worker counts in UTC; its
	// log times are UTC too. The image is UTC already.
	time.Local = time.UTC

	// 3. Apply the search index's settings before any job writes to it. The
	// worker does so, not serve: it is the index's writer, and a search
	// index that is down then stops no one signing in.
	index := meilisearch.New(cfg.Search.URL, cfg.Search.Key, cfg.Search.IndexPrefix)
	prepareCtx, cancel := context.WithTimeout(ctx, prepareSearchTimeout)
	err = index.Prepare(prepareCtx)
	cancel()
	if err != nil {
		return err
	}

	// 4. Open the store for message content, creating its bucket if missing.
	// The worker does so, not serve: it writes most content, and a store
	// that is down then stops no one signing in; serve connects without
	// asking.
	content, err := s3.Open(ctx, s3Settings(cfg.S3))
	if err != nil {
		return fmt.Errorf("open object store: %w", err)
	}

	// 5. Open the database and build the services the workflows call. A
	// sync write saves jobs in its transaction, e.g. the deletion of
	// deleted messages' content, through a DBOS client: DBOS refuses a
	// workflow's own context in a caller's transaction. Not ctx: it ends
	// at the shutdown signal, while running steps still unwind; step 7
	// closes the client after them.
	db, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	client, err := dbos.NewClient(context.WithoutCancel(ctx), cfg.DatabaseURL, logger)
	if err != nil {
		db.Close()
		return fmt.Errorf("open DBOS client: %w", err)
	}
	db = db.WithWorkflows(client)

	// The mailer decrypts the saved SMTP password, and the public URL starts
	// the notices' links and names amplop to mail servers.
	sender := smtp.NewSender(cfg.PublicURL.Hostname()).WithTimeout(backgroundSendTimeout)
	mailer := systememail.NewMailer(db, cfg.Encryption, sender, logger)
	services := dbos.Services{
		EmailVerificationCleanup:    emailverification.NewCleanup(db, time.Now),
		RegistrationCleanup:         registration.NewCleanup(db, time.Now),
		PasswordResetCleanup:        passwordreset.NewCleanup(db, time.Now),
		PasswordResetAttemptCleanup: passwordreset.NewAttemptCleanup(db, time.Now),
		ConnectStateCleanup:         connectedaccount.NewStateCleanup(db, time.Now),
		RecoveryNotices:             account.NewRecoveryNotices(db, mailer, cfg.PublicURL),
		PasswordResetLinks:          passwordreset.NewLinks(db, mailer, cfg.PublicURL, time.Now),
		PasswordChangedNotices:      passwordreset.NewNotices(db, mailer, cfg.PublicURL),
		MessageContent:              content,
		MessageContentCleanup:       messagecontent.NewCleanup(content, db, time.Now),
	}
	indexer := search.NewIndexer(index, db, messagecontent.NewTexts(content, db))
	services.SearchIndex = indexer
	services.SearchRebuild = search.NewRebuild(index, db, indexer)
	if cfg.Google != nil {
		// Only when configured, so the interface stays nil: removals saved
		// while a client was configured then wait for one. Revoking and
		// refreshing send no redirect URI, so the worker's client has none.
		client := google.New(google.Settings{
			ClientID:     cfg.Google.ClientID,
			ClientSecret: cfg.Google.ClientSecret,
			BaseURL:      cfg.Google.BaseURL,
		}, time.Now)
		services.AccountRemovals = connectedaccount.NewRemovals(db, cfg.Encryption, client)
		access := connectedaccount.NewAccess(db, cfg.Encryption, client, time.Now)
		services.OutgoingMessages = outgoingmessage.NewSending(db, access, client, time.Now)
		services.FullSyncs = mailsync.NewFullSync(db, client, access, time.Now)
		services.Polls = mailsync.NewPoll(db, client, access, time.Now)
		services.SyncSchedule = mailsync.NewSchedule(db, client, access, time.Now)
		services.MessageBodies = messagecontent.NewFetcher(messagecontent.NewContents(content, db), db, client, access, time.Now, logger)
	}
	w, err := dbos.NewWorker(cfg.DatabaseURL, cfg.WorkerID, services, dbos.DefaultJobs(), logger)
	if err != nil {
		db.Close()
		return errors.Join(fmt.Errorf("open DBOS: %w", err), client.Close())
	}

	// 6. Launch DBOS: it resumes this worker's unfinished runs, then takes
	// queued and scheduled ones. Launch shuts DBOS down itself when it
	// fails.
	if err := w.Launch(); err != nil {
		db.Close()
		return errors.Join(fmt.Errorf("launch DBOS: %w", err), client.Close())
	}

	// 7. Once step 8 returns, stop DBOS, which leaves unfinished runs
	// pending for the next start, then the client its steps save jobs
	// through.
	defer func() {
		shutdownErr := w.Shutdown()
		// A step still running past the shutdown budget may hold a
		// connection, and Close would wait for it; exiting frees it.
		if shutdownErr == nil {
			shutdownErr = client.Close()
			db.Close()
		}
		err = errors.Join(err, shutdownErr)
	}()

	// 8. Answer health checks until ctx is cancelled.
	return listen(ctx, cfg.WorkerHTTPAddr, workerHealth(), logger)
}

// s3Settings returns the s3 package's settings for the store in cfg.
func s3Settings(cfg config.S3) s3.Settings {
	return s3.Settings{
		Endpoint:        cfg.Endpoint,
		AccessKeyID:     cfg.AccessKeyID,
		SecretAccessKey: cfg.SecretAccessKey,
		Bucket:          cfg.Bucket,
	}
}
