// Package identity builds the identity area: accounts, members,
// first-administrator setup, administrator recovery, sign-in, two-factor,
// registration, email verification, password reset and system email.
// [New] builds every feature once; a role then mounts what it runs, the
// HTTP operations with [Area.MountAPI] or the background jobs with
// [Area.MountJobs]. [NewRecovery] builds administrator recovery alone.
//
// DESIGN: [New] does no I/O: it opens no connection and no file, and asks
// nothing of the database or a mail server. So amplop export-openapi builds the
// area with no database behind it, to describe the operations, and a role
// that mounts one half builds the other at no cost.
package identity

import (
	"context"
	"log/slog"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/identity/account"
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/identityapi"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/members"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/encryption"
	"amplop/internal/util/sensitive"
)

// backgroundSendTimeout bounds one email a job sends. No request waits for
// it, so a slow server gets time to answer the message, which makes a send
// cut short there, and so possibly sent twice, rarer: RFC 5321 section
// 4.5.3.2.6 gives a server up to 10 minutes for that answer.
const backgroundSendTimeout = 5 * time.Minute

// Area is the identity area, built: every feature's services, ready to be
// mounted.
type Area struct {
	api    identityapi.Services
	jobs   identityjobs.Services
	setup  *setup.Service
	logger *slog.Logger
}

// New builds the identity area on the database behind pool, saving its
// jobs through client. keys seals and opens stored secrets, publicURL
// starts the links it emails, setupToken guards first-administrator setup
// (empty leaves setup unconfigured), and sender sends its email: as given
// inside a request, with backgroundSendTimeout from a job. Its services
// count expiries by now and log to logger.
func New(pool *pgxpool.Pool, client *dbosutil.Client, keys *encryption.Keyring, publicURL *url.URL, setupToken sensitive.Text, sender *smtp.Sender, now func() time.Time, logger *slog.Logger) *Area {
	db := newStore(pool, client)

	// Shared by several features.
	throttle := session.NewThrottle(db, now)
	codeThrottle := totp.NewThrottle(db, now, logger)
	sessions := session.NewService(db, account.NewService(db), throttle, now)
	requestMailer := systememail.NewMailer(db, keys, sender, logger)
	jobMailer := systememail.NewMailer(db, keys, sender.WithTimeout(backgroundSendTimeout), logger)
	setups := setup.NewService(db, setupToken.Reveal(), now)

	return &Area{
		api: identityapi.Services{
			EmailVerification:       emailverification.NewService(db, requestMailer, publicURL, now),
			Members:                 members.NewService(db, now),
			SystemEmail:             systememail.NewService(db, keys, now),
			TestMessages:            systememail.NewTestMessages(db, requestMailer, now),
			Registration:            registration.NewService(db, now),
			RegistrationRequests:    registration.NewRequests(db, requestMailer, publicURL, now, logger),
			RegistrationCompletion:  registration.NewCompletion(db, now),
			PasswordResetRequests:   passwordreset.NewRequests(db, now),
			PasswordResetCompletion: passwordreset.NewCompletion(db, now),
			Disabler:                totp.NewDisabler(db, keys, totp.NewVerifier(now), codeThrottle),
			Backups:                 totp.NewBackups(db, keys, totp.NewVerifier(now), codeThrottle, now),
			CodeSignIn:              session.NewCodeSignIn(db, keys, totp.NewVerifier(now), codeThrottle, now),
			Enrollment:              session.NewEnrollment(db, now),
			TOTP:                    totp.NewService(db, keys, sessions, totp.NewVerifier(now), codeThrottle, now),
			Setup:                   setups,
			Session:                 sessions,
			FirstAdminSignIn:        sessions,
			Throttle:                throttle,
			Now:                     now,
		},
		jobs: identityjobs.Services{
			EmailVerificationCleanup:    emailverification.NewCleanup(db, now),
			RegistrationCleanup:         registration.NewCleanup(db, now),
			PasswordResetCleanup:        passwordreset.NewCleanup(db, now),
			PasswordResetAttemptCleanup: passwordreset.NewAttemptCleanup(db, now),
			RecoveryNotices:             recovery.NewNotices(db, jobMailer, publicURL),
			PasswordResetLinks:          passwordreset.NewLinks(db, jobMailer, publicURL, now),
			PasswordChangedNotices:      passwordreset.NewNotices(db, jobMailer, publicURL),
		},
		setup:  setups,
		logger: logger,
	}
}

// NewRecovery returns administrator recovery alone, for amplop
// recover-admin: on the database behind pool, saving its notice through
// client, dating what it saves by now.
func NewRecovery(pool *pgxpool.Pool, client *dbosutil.Client, now func() time.Time) *recovery.Service {
	// Only the database and the job client, so the command works when
	// another setting is wrong.
	return recovery.NewService(newStore(pool, client), now)
}

// newStore returns identity's database code on pool, which saves the
// area's jobs through client.
func newStore(pool *pgxpool.Pool, client *dbosutil.Client) *identitystore.DB {
	return identitystore.New(pool, identityjobs.NewClient(client))
}

// Checker returns identity's access check, which the HTTP kit asks about
// every operation that needs a session.
func (a *Area) Checker() httpapi.Checker {
	return a.api.Checker()
}

// MountAPI adds identity's operations to api.
func (a *Area) MountAPI(api *httpapi.API) {
	identityapi.Register(api, a.api)
}

// MountJobs adds identity's jobs to w, waiting and retrying as waits says.
// It returns the error [identityjobs.Register] returns.
func (a *Area) MountJobs(w *dbosutil.Worker, waits identityjobs.Waits) error {
	return identityjobs.Register(w, a.jobs, waits, a.logger)
}

// SetupDone reports whether the first administrator exists. It returns
// the storage's error.
func (a *Area) SetupDone(ctx context.Context) (bool, error) {
	status, err := a.setup.Status(ctx)
	return status == setup.StatusDone, err
}
