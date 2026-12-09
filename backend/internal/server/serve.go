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
	"time"

	"amplop/internal/identity"
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/infra/config"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/httpapi"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/webapp"
	"amplop/internal/mail"
	"amplop/internal/mail/mailapi"
	"amplop/internal/mail/messagecontent/s3"
	"amplop/internal/mail/provider/google"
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

	// 3. Build both areas, then warn when setup is done but its token is
	// still configured.
	identityArea := identity.New(pool, client, cfg.Encryption, cfg.PublicURL, cfg.SetupToken,
		smtp.NewSender(cfg.PublicURL.Hostname(), now), now, logger)
	// Meilisearch is asked only when a member searches, so an index that is
	// down keeps no one from signing in. The content store comes without
	// the bucket check of the worker's s3.Open: a store that is down then
	// stops no one signing in, only reading message content.
	mailArea := mail.New(pool, client, cfg.Encryption,
		googleClient(cfg.Google, mailapi.GoogleCallbackURL(cfg.PublicURL), now),
		s3.New(s3Settings(cfg.S3)), searchIndex(cfg.Search), now, logger)

	if !cfg.SetupToken.IsZero() {
		done, err := identityArea.SetupDone(ctx)
		if err != nil {
			return fmt.Errorf("check setup status: %w", err)
		}
		if done {
			logger.WarnContext(ctx, "setup is complete; remove AMPLOP_SETUP_TOKEN from configuration")
		}
	}

	// 4. Build the API from both areas.
	api := newAPI(logger, identityArea, mailArea, httpapi.Options{Now: now, RequestTimeout: cfg.RequestTimeout})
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
		ClientSecret: settings.ClientSecret.Reveal(),
		RedirectURL:  redirectURL,
		BaseURL:      settings.BaseURL,
	}, now)
}

// searchIndex returns the search index in cfg, without asking it.
func searchIndex(cfg config.Search) *meilisearch.Index {
	return meilisearch.New(cfg.URL, cfg.Key.Reveal(), cfg.IndexPrefix)
}
