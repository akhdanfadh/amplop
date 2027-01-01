// Package identity builds the identity area: accounts, members,
// first-administrator setup, administrator recovery, sign-in, two-factor,
// registration, email verification, password reset, system email, and
// maintenance.
package identity

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/identity/account"
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/identityapi"
	"amplop/internal/identity/identitycli"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/members"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/restorenotice"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/encryption"
	"amplop/internal/util/sensitive"
)

// Area is the identity area, built: its operations and its jobs, each
// ready to be mounted, its access check, first-administrator setup, and
// its stored secrets.
type Area struct {
	mountAPI   func(api *httpapi.API)
	mountJobs  func(w *dbosutil.Worker, waits identityjobs.Waits) error
	checker    httpapi.Checker
	setup      *setup.Service
	twoFactor  *totp.Service
	systemMail *systememail.Service
}

// New builds the identity area on the database behind pool, saving its
// jobs through client. It builds every feature once and does no I/O: it
// opens no connection and no file, and asks nothing of the database or a
// mail server.
//
// keys seals and opens stored secrets, hashMemory is the KiB its password
// hashes may use at once (zero is amplop's own), publicURL starts the links
// it emails, setupToken guards first-administrator setup (empty leaves
// setup unconfigured), and sender sends its email. Its services count
// expiries by now and log to logger.
func New(pool *pgxpool.Pool, client *dbosutil.Client, keys *encryption.Keyring, hashMemory int64, publicURL *url.URL, setupToken sensitive.Text, sender *smtp.Sender, now func() time.Time, logger *slog.Logger) *Area {
	db := newStore(pool, client)
	// One budget for every feature that hashes, so it bounds the process.
	budget := passwordhash.NewBudget(hashMemory) //nolint:forbidigo // The one budget of a running copy.

	maintenanceService := maintenance.New(db, now)
	verifier := totp.NewVerifier(db, keys, budget, now, logger)
	sessions := session.New(db, account.New(db, budget), verifier, now, logger)
	twoFactor := totp.New(db, verifier, keys, budget, now)
	systemMail := systememail.New(db, keys, sender, publicURL, now, logger)
	setups := setup.New(db, sessions, budget, setupToken, now)
	// One service per feature serves both the API and the jobs. Email
	// verification and registration send inside a request, and their jobs only
	// clean up. Password reset sends only from its jobs.
	verification := emailverification.New(db, systemMail, publicURL, now)
	registrations := registration.New(db, systemMail, maintenanceService, budget, publicURL, now, logger)
	passwordResets := passwordreset.New(db, systemMail, maintenanceService, budget, publicURL, now)
	memberService := members.New(db, now)
	recoveries := recovery.New(db, systemMail, publicURL)
	restoreNotices := restorenotice.New(db, systemMail, publicURL, now)

	return &Area{
		mountAPI: func(api *httpapi.API) {
			identityapi.Register(api, setups, sessions, twoFactor, systemMail, verification, memberService, maintenanceService, registrations, passwordResets, restoreNotices, now)
		},
		mountJobs: func(w *dbosutil.Worker, waits identityjobs.Waits) error {
			return identityjobs.Register(w, sessions, twoFactor, systemMail, verification, registrations, passwordResets, restoreNotices, recoveries, waits, logger)
		},
		checker:    identityapi.Checker(sessions),
		setup:      setups,
		twoFactor:  twoFactor,
		systemMail: systemMail,
	}
}

// RecoveryOptions says what a recovery does beyond the account.
type RecoveryOptions = recovery.Options

// RecoverAdmin runs administrator recovery alone, for amplop
// recover-admin: for the administrator with email, as options asks, on the
// database behind pool, saving its notice through client, dating what it saves
// by now. It reads the new password from input, or with readPassword when set, and
// writes to output. It returns the error [identitycli.RecoverAdmin]
// returns.
func RecoverAdmin(ctx context.Context, pool *pgxpool.Pool, client *dbosutil.Client, email string, options RecoveryOptions, input io.Reader, output io.Writer, readPassword func() (sensitive.Text, error), now func() time.Time) error {
	budget := passwordhash.NewBudget(0) //nolint:forbidigo // The command is a process of its own.

	// Only the database and the job client, so the command works when
	// another setting is wrong.
	command := recovery.NewCommand(newStore(pool, client), budget, now)
	return identitycli.RecoverAdmin(ctx, command, email, options, identitycli.Console{Input: input, Output: output, ReadPassword: readPassword})
}

// StartMaintenance starts maintenance for the host operator, for amplop
// start-maintenance, on the database behind pool, dating the start by now.
// client is there only because identity's store takes one: a start saves no
// job. It reports whether it started one, and returns the storage's error.
func StartMaintenance(ctx context.Context, pool *pgxpool.Pool, client *dbosutil.Client, now func() time.Time) (bool, error) {
	return maintenance.New(newStore(pool, client), now).StartAsOperator(ctx)
}

// ErrSystemEmailNotTested means [EndMaintenance] changed nothing: an active
// member's password would expire, and system email has passed no test message
// since the restore.
var ErrSystemEmailNotTested = maintenance.ErrSystemEmailNotTested

// Ending is what [EndMaintenance] did.
type Ending = maintenance.Ending

// What [Ending.MemberPasswords] says of a restore's end with members.
const (
	PasswordsExpired = maintenance.PasswordsExpired
	PasswordsKept    = maintenance.PasswordsKept
)

// EndMaintenance ends maintenance for the host operator, for amplop
// end-maintenance, on the database behind pool, dating the end by now. client
// saves the area's jobs. It returns what it did, or the storage's error. With
// [ErrSystemEmailNotTested] only [Ending.AdminExpired] is set.
func EndMaintenance(ctx context.Context, pool *pgxpool.Pool, client *dbosutil.Client, now func() time.Time) (Ending, error) {
	return maintenance.New(newStore(pool, client), now).EndAsOperator(ctx)
}

// newStore returns identity's database code on pool, which saves the
// area's jobs through client.
func newStore(pool *pgxpool.Pool, client *dbosutil.Client) *identitystore.DB {
	return identitystore.New(pool, identityjobs.NewClient(client))
}

// Checker returns identity's access check, which the HTTP kit asks about
// every operation that needs a session.
func (a *Area) Checker() httpapi.Checker { return a.checker }

// MountAPI adds identity's operations to api.
func (a *Area) MountAPI(api *httpapi.API) { a.mountAPI(api) }

// MountJobs adds identity's jobs to w, waiting and retrying as waits says.
// It returns the error [identityjobs.Register] returns.
func (a *Area) MountJobs(w *dbosutil.Worker, waits identityjobs.Waits) error {
	return a.mountJobs(w, waits)
}

// SetupDone reports whether the first administrator exists. It returns
// the storage's error.
func (a *Area) SetupDone(ctx context.Context) (bool, error) {
	status, err := a.setup.Status(ctx)
	return status == setup.StatusDone, err
}

// StoredSecrets returns the area's stored secrets that a check of the keys
// counts, as each feature's StoredSecrets chooses them. It returns the
// storage's error.
func (a *Area) StoredSecrets(ctx context.Context) ([]encryption.StoredSecret, error) {
	factors, err := a.twoFactor.StoredSecrets(ctx)
	if err != nil {
		return nil, err
	}
	password, err := a.systemMail.StoredSecrets(ctx)
	return append(factors, password...), err
}

// MarkEmailUntestedIfUnreadable marks system email as untested if no key
// opens its password, which pauses open registration. It returns the
// storage's error.
func (a *Area) MarkEmailUntestedIfUnreadable(ctx context.Context) error {
	return a.systemMail.MarkUntestedIfUnreadable(ctx)
}
