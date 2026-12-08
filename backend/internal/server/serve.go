// Package server runs amplop's two processes: [Serve] answers the API and
// serves the web app, and [RunWorker] runs background work.
//
// DESIGN: Each takes its settings, clock, logger, and listener as values,
// and amplop's code under it reads the process's environment only to
// refuse DBOS's own DBOS__APPVERSION and DBOS__VMID, so a test can start
// either on its own database with its own clock, and start each more than
// once in one process. Libraries still read their own variables, e.g.
// Gin's GIN_MODE and the DBOS SDK's DBOS__ ones.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/identityapi"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/members"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/httpapi"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/webapp"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/conversation"
	"amplop/internal/mail/label"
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

// Serve connects to the database in cfg and opens a DBOS client for the
// jobs requests save, then serves the API on listener until ctx is
// cancelled. The services and httpapi count expiries and limits by now,
// and date what they save and send by it; durations and network deadlines
// stay on the real clock. logger receives every service's lines and one
// per request. Serve closes listener, also when it fails before serving.
// It returns the error that stopped it, joined with any error closing the
// DBOS client.
func Serve(ctx context.Context, cfg config.Config, now func() time.Time, logger *slog.Logger, listener net.Listener) (err error) {
	defer listener.Close() //nolint:errcheck // Serving closes it too; a second Close only reports that.

	// 1. Open the database. Its connections show as amplop serve, so an
	// operator tells them from a worker's; DBOS names its own connections
	// after its application name, whatever the URL says.
	pool, err := postgres.Open(ctx, cfg.DatabaseURL.Reveal(), "amplop serve")
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer pool.Close()

	// 2. Open the DBOS client that saves background jobs with the changes
	// that need them, e.g. a reset link's with its request; the worker runs
	// them. Not ctx: it ends at the shutdown signal, while requests still
	// drain; Close stops the client after them.
	client, err := dbosutil.NewClient(context.WithoutCancel(ctx), cfg.DatabaseURL.Reveal(), logger)
	if err != nil {
		return fmt.Errorf("open DBOS client: %w", err)
	}
	defer func() { err = errors.Join(err, client.Close()) }()
	mailJobs := mailjobs.NewClient(client)
	identityDB, mailDB := identitystore.New(pool, identityjobs.NewClient(client)), mailstore.New(pool, mailJobs)

	// 3. Warn when setup is done but its token is still configured.
	setups := setup.NewService(identityDB, cfg.SetupToken.Reveal(), now)
	if !cfg.SetupToken.IsZero() {
		status, err := setups.Status(ctx)
		if err != nil {
			return fmt.Errorf("check setup status: %w", err)
		}
		if status == setup.StatusDone {
			logger.WarnContext(ctx, "setup is complete; remove AMPLOP_SETUP_TOKEN from configuration")
		}
	}

	// 4. Build the services and the API.
	throttle := session.NewThrottle(identityDB, now)
	codeThrottle := totp.NewThrottle(identityDB, now, logger)
	accounts := account.NewService(identityDB)
	sessions := session.NewService(identityDB, accounts, throttle, now)
	mailer := systememail.NewMailer(identityDB, cfg.Encryption, smtp.NewSender(cfg.PublicURL.Hostname(), now), logger)
	connectedAccounts := connectedaccount.NewService(mailDB, cfg.Encryption, now)
	identity := identityapi.Services{
		EmailVerification:       emailverification.NewService(identityDB, mailer, cfg.PublicURL, now),
		Members:                 members.NewService(identityDB, now),
		SystemEmail:             systememail.NewService(identityDB, cfg.Encryption, now),
		TestMessages:            systememail.NewTestMessages(identityDB, mailer, now),
		Registration:            registration.NewService(identityDB, now),
		RegistrationRequests:    registration.NewRequests(identityDB, mailer, cfg.PublicURL, now, logger),
		RegistrationCompletion:  registration.NewCompletion(identityDB, now),
		PasswordResetRequests:   passwordreset.NewRequests(identityDB, now),
		PasswordResetCompletion: passwordreset.NewCompletion(identityDB, now),
		Disabler:                totp.NewDisabler(identityDB, cfg.Encryption, totp.NewVerifier(now), codeThrottle),
		Backups:                 totp.NewBackups(identityDB, cfg.Encryption, totp.NewVerifier(now), codeThrottle, now),
		CodeSignIn:              session.NewCodeSignIn(identityDB, cfg.Encryption, totp.NewVerifier(now), codeThrottle, now),
		Enrollment:              session.NewEnrollment(identityDB, now),
		TOTP:                    totp.NewService(identityDB, cfg.Encryption, sessions, totp.NewVerifier(now), codeThrottle, now),
		Setup:                   setups,
		Session:                 sessions,
		FirstAdminSignIn:        sessions,
		Throttle:                throttle,
		Now:                     now,
	}
	services := httpapi.Services{
		ConnectedAccounts: connectedAccounts,
		OutgoingMessages:  outgoingmessage.NewService(mailDB, connectedAccounts, now),
		Syncs:             mailsync.NewService(mailDB, mailJobs, now),
		Conversations:     conversation.NewService(mailDB, google.WebApp{}),
		// Meilisearch is asked only when a member searches, so an index
		// that is down keeps no one from signing in.
		Search:         search.NewSearcher(meilisearch.New(cfg.Search.URL, cfg.Search.Key.Reveal(), cfg.Search.IndexPrefix), mailDB),
		Now:            now,
		RequestTimeout: cfg.RequestTimeout,
	}
	// Without the bucket check of the worker's s3.Open: a store that is
	// down then stops no one signing in, only reading message content.
	content := s3.New(s3Settings(cfg.S3))
	services.MessageContent = messagecontent.NewReader(content, mailDB, nil)
	if cfg.Google != nil {
		// Only when configured, so the interface stays nil and Gmail is not
		// offered otherwise.
		client := googleClient(cfg.Google, cfg.PublicURL, now)
		services.Connections = connectedaccount.NewConnections(mailDB, connectedAccounts, client, now)
		// Content a member opens before the worker stored it is fetched in
		// the request, at this process's own Gmail pace.
		access := connectedaccount.NewAccess(mailDB, cfg.Encryption, client, now)
		fetcher := messagecontent.NewFetcher(messagecontent.NewContents(content, mailDB), mailDB, client, access, now, logger)
		services.MessageContent = messagecontent.NewReader(content, mailDB, fetcher)
		services.ConversationActions = conversation.NewActionService(mailDB, access, client, logger)
		services.Labels = label.NewService(mailDB, access, client, logger)
	}
	api := newAPI(logger, identity, services)
	if err := api.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		return fmt.Errorf("configure trusted proxies: %w", err)
	}

	// 5. Serve the web app when this build has one.
	build, err := webapp.Load(webapp.Files())
	switch {
	case errors.Is(err, webapp.ErrNoBuild):
		logger.WarnContext(ctx, "this build has no web app; paths outside /api answer 404")
	case err != nil:
		return fmt.Errorf("load web app: %w", err)
	default:
		api.ServeWebApp(build)
	}

	// 6. Serve until ctx is cancelled.
	return listen(ctx, listener, api.Handler(), logger)
}

// googleClient returns the Google client for settings, sending members back
// to the amplop served at publicURL, with tokens' lifetimes counted by now.
func googleClient(settings *config.Google, publicURL *url.URL, now func() time.Time) *google.Client {
	return google.New(google.Settings{
		ClientID:     settings.ClientID,
		ClientSecret: settings.ClientSecret.Reveal(),
		RedirectURL:  httpapi.GoogleCallbackURL(publicURL),
		BaseURL:      settings.BaseURL,
	}, now)
}
