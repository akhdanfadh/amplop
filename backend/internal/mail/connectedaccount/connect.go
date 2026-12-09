package connectedaccount

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"
	"uuid"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// stateLifetime is how long a member has to finish at Google: long enough to
// sign in and read the consent page, short enough that a stray link soon
// stops working.
const stateLifetime = 10 * time.Minute

// startLimit bounds a member's unfinished starts: a finished flow deletes
// its state, so only abandoned ones count, and each counts until it
// expires. amplop's choice, so one member cannot fill the table between
// cleanups.
var startLimit = attemptlimit.Limit{Window: stateLifetime, Max: 5}

// errorAccessDenied is the error Google's redirect carries when the member
// declines (RFC 6749 section 4.1.2.1).
const errorAccessDenied = "access_denied"

// Errors that end the connect flow. None includes a state, code, token, or
// email.
var (
	// ErrStateInvalid means the callback's state is unknown, used, expired,
	// or from another session.
	ErrStateInvalid = errors.New("connect state is invalid or expired")
	// ErrCancelled means the member declined on Google's consent page.
	ErrCancelled = errors.New("connecting was cancelled at Google")
	// ErrGmailNotGranted means the member unticked Gmail access.
	ErrGmailNotGranted = errors.New("gmail access was not granted")
	// ErrEmailNotVerified means Google does not vouch for the account's email.
	ErrEmailNotVerified = errors.New("google has not verified the account's email")
	// ErrNoGmail means the Google account has no Gmail, e.g. a Workspace
	// account whose administrator turned Gmail off.
	ErrNoGmail = errors.New("the google account has no gmail")
	// ErrStartThrottled means the member has too many unfinished starts.
	ErrStartThrottled = errors.New("too many unfinished gmail connections")
)

// Answers from Google the member cannot fix, all shown as a failure.
var (
	errNoSession      = errors.New("no session")
	errAuthorization  = errors.New("google refused the authorization request")
	errNoCode         = errors.New("callback has no code")
	errNoGrantToken   = errors.New("google sent no refresh token")
	errProfileMailbox = errors.New("gmail profile is for another mailbox")
	errGoogleEmail    = errors.New("google sent an email amplop cannot store")
)

// Grant is what Google returns for an authorization code, as the adapter
// read and checked it.
type Grant struct {
	// RefreshToken is empty when Google sent none.
	RefreshToken string `json:"-"`
	// AccessToken is used once, to check the mailbox.
	AccessToken AccessToken `json:"-"`
	// Identity comes from the ID token in the same response.
	Identity      Identity
	EmailVerified bool
	// GmailGranted is whether the member left Gmail access ticked.
	GmailGranted bool
}

// String returns g without its tokens, so printing a grant leaks neither.
func (g Grant) String() string {
	return fmt.Sprintf("Grant{Subject: %q, EmailVerified: %t, GmailGranted: %t}", g.Identity.Subject, g.EmailVerified, g.GmailGranted)
}

// GoString returns the same for %#v.
func (g Grant) GoString() string {
	return g.String()
}

// Profile is the Gmail mailbox an access token reaches.
type Profile struct {
	Email string
}

// googleClient is Google's side of the flow.
type googleClient interface {
	// AuthCodeURL returns the consent page address for state, with a PKCE
	// challenge for verifier.
	AuthCodeURL(state, verifier string) string
	// Exchange trades code and its verifier for a grant. It returns an error
	// when Google refuses the code or its ID token fails a check.
	Exchange(ctx context.Context, code, verifier string) (Grant, error)
	// Profile returns the mailbox accessToken reaches. It returns
	// [ErrNoGmail] when the Google account has none.
	Profile(ctx context.Context, accessToken AccessToken) (Profile, error)
}

// ConnectState is one start of the flow, saved until its callback.
type ConnectState struct {
	StateHash [sha256.Size]byte
	UserID    memberid.ID
	SessionID uuid.UUID
	// AccountID is the account to reconnect; 0 connects a new one.
	AccountID    int64
	CodeVerifier string
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

// String returns s without its verifier.
func (s ConnectState) String() string {
	return fmt.Sprintf("ConnectState{UserID: %d, AccountID: %d, ExpiresAt: %s}", s.UserID.Int64(), s.AccountID, s.ExpiresAt)
}

// GoString returns the same for %#v.
func (s ConnectState) GoString() string {
	return s.String()
}

// connectStorage keeps connect states.
type connectStorage interface {
	// InsertConnectState locks userID, calls create with when each of its
	// saved states was created, and saves the state create returns, in one
	// transaction. It returns [ErrDeactivated] when userID is deactivated or
	// gone. An error from create saves nothing and is returned unchanged.
	InsertConnectState(ctx context.Context, userID memberid.ID, create func(started []time.Time) (ConnectState, error)) error
	// DeleteConnectState deletes the state saved under stateHash and returns
	// it, or [ErrStateInvalid] when there is none.
	DeleteConnectState(ctx context.Context, stateHash [sha256.Size]byte) (ConnectState, error)
}

// Callback is what Google's redirect brings back: the state, and either a
// code or an error.
type Callback struct {
	State string
	Code  string
	Error string
}

// Connections runs the connect flow: [Connections.Start] sends the member to
// Google, and [Connections.Finish] saves what Google sends back. It exists
// only when a Google client is configured.
type Connections struct {
	storage  connectStorage
	accounts *Service
	google   googleClient
	now      func() time.Time
}

// NewConnections returns the flow given storage, the account rules it saves
// with, a configured Google client, and a clock.
func NewConnections(storage connectStorage, accounts *Service, google googleClient, now func() time.Time) *Connections {
	return &Connections{storage: storage, accounts: accounts, google: google, now: now}
}

// Start saves a new state for userID's session sessionID and returns the
// address of Google's consent page. accountID names the account to
// reconnect, or is 0 to connect a new one. It returns [ErrNotFound] when
// userID has no account accountID, an [*attemptlimit.Error] wrapping
// [ErrStartThrottled] when userID has too many unfinished starts, and
// [ErrDeactivated] when userID was deactivated since its session was
// checked.
func (c *Connections) Start(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, accountID int64) (string, error) {
	if sessionID == (uuid.UUID{}) {
		return "", errNoSession
	}

	// 1. Refuse a reconnect of an account the member does not have, before
	// saving a state that names it. A disconnect after this check deletes
	// the state with the account.
	if accountID != 0 {
		accounts, err := c.accounts.List(ctx, userID)
		if err != nil {
			return "", err
		}
		if !hasAccount(accounts, accountID) {
			return "", ErrNotFound
		}
	}

	// 2. Save the state before the member can use it, unless the member has
	// too many unfinished starts. The verifier is a second random secret:
	// base64url is a valid PKCE verifier.
	state, stateHash := randomsecret.New()
	verifier, _ := randomsecret.New()
	err := c.storage.InsertConnectState(ctx, userID, func(started []time.Time) (ConnectState, error) {
		now := c.now().UTC()
		if wait := attemptlimit.Wait(started, now, startLimit); wait > 0 {
			return ConnectState{}, &attemptlimit.Error{Err: ErrStartThrottled, Wait: wait}
		}
		return ConnectState{
			StateHash:    stateHash,
			UserID:       userID,
			SessionID:    sessionID,
			AccountID:    accountID,
			CodeVerifier: verifier.Reveal(),
			CreatedAt:    now,
			ExpiresAt:    now.Add(stateLifetime),
		}, nil
	})
	if err != nil {
		return "", err
	}
	return c.google.AuthCodeURL(state.Reveal(), verifier.Reveal()), nil
}

// Finish ends the flow userID's session sessionID started with callback's
// state: it trades the code for a grant, checks it and the mailbox, and
// connects or reconnects the account, which it returns. The state works
// once, whatever the outcome.
//
// It returns [ErrStateInvalid], [ErrCancelled], [ErrGmailNotGranted],
// [ErrEmailNotVerified], [ErrNoGmail], [ErrAlreadyConnected],
// [ErrDifferentAccount], or
// [ErrNotFound] when the reconnected account went in the moment before the
// save; any other error is a failure the member cannot fix.
//
// DESIGN: a grant that is not saved is left alone at Google, not revoked.
// Revoking any token ends the Google account's whole grant to amplop's
// Google project, which another connection of the same account in the
// instance may be using.
func (c *Connections) Finish(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, callback Callback) (Account, error) {
	// 1. Take the state, so it cannot be used again whatever follows.
	hash, err := randomsecret.Hash(sensitive.NewText(callback.State))
	if err != nil {
		return Account{}, ErrStateInvalid
	}
	state, err := c.storage.DeleteConnectState(ctx, hash)
	if err != nil {
		return Account{}, err
	}

	// 2. Refuse a state another session started, or one that expired, before
	// anything reaches Google: the code may be someone else's.
	if err := checkState(state, userID, sessionID, c.now()); err != nil {
		return Account{}, err
	}

	// 3. Refuse what Google refused, before trading a code that is not there.
	switch {
	case callback.Error == errorAccessDenied:
		return Account{}, ErrCancelled
	case callback.Error != "":
		return Account{}, errAuthorization
	case callback.Code == "":
		return Account{}, errNoCode
	}

	// 4. Trade the code. Only this state holds the verifier, so a code taken
	// from someone else's browser is useless here.
	grant, err := c.google.Exchange(ctx, callback.Code, state.CodeVerifier)
	if err != nil {
		return Account{}, fmt.Errorf("exchange code: %w", err)
	}

	// 5. Refuse a grant amplop cannot use before spending a Gmail call on it.
	switch {
	// Jobs reach Gmail later only with a refresh token, which Google sends
	// for offline access with the consent prompt.
	case grant.RefreshToken == "":
		return Account{}, errNoGrantToken
	// Google's granular consent lets the member untick Gmail access.
	case !grant.GmailGranted:
		return Account{}, ErrGmailNotGranted
	// amplop's choice: the member never types the email, so it must be one
	// Google vouches for.
	case !grant.EmailVerified:
		return Account{}, ErrEmailNotVerified
	}

	// 6. Confirm that the token reaches the Google account's own mailbox
	// before saving it.
	if err := c.validateMailbox(ctx, grant); err != nil {
		return Account{}, err
	}

	// 7. Save the account, or replace the reconnected one's token.
	account, err := c.save(ctx, userID, state.AccountID, grant)
	if errors.Is(err, emailaddress.ErrInvalid) {
		// The email came from Google; the member typed nothing to fix.
		return Account{}, errGoogleEmail
	}
	return account, err
}

// save connects grant as a new account of userID, or, when accountID is not
// 0, reconnects that account with it, and returns the account.
func (c *Connections) save(ctx context.Context, userID memberid.ID, accountID int64, grant Grant) (Account, error) {
	if accountID == 0 {
		return c.accounts.Connect(ctx, userID, grant.Identity, grant.RefreshToken)
	}
	return c.accounts.Reconnect(ctx, userID, accountID, grant.Identity, grant.RefreshToken)
}

// validateMailbox returns nil when grant's access token reaches the Gmail
// mailbox of grant's identity, and an error otherwise.
func (c *Connections) validateMailbox(ctx context.Context, grant Grant) error {
	profile, err := c.google.Profile(ctx, grant.AccessToken)
	if errors.Is(err, ErrNoGmail) {
		return ErrNoGmail
	}
	if err != nil {
		return fmt.Errorf("read gmail profile: %w", err)
	}
	mailbox, mailboxErr := emailaddress.Parse(profile.Email)
	tokenEmail, tokenErr := emailaddress.Parse(grant.Identity.Email)
	if mailboxErr != nil || tokenErr != nil {
		return errGoogleEmail
	}
	if mailbox != tokenEmail {
		return errProfileMailbox
	}
	return nil
}

// checkState returns [ErrStateInvalid] unless state was started by userID's
// session sessionID and has not expired at now.
func checkState(state ConnectState, userID memberid.ID, sessionID uuid.UUID, now time.Time) error {
	if state.UserID != userID || state.SessionID != sessionID || !now.Before(state.ExpiresAt) {
		return ErrStateInvalid
	}
	return nil
}

// hasAccount reports whether accounts includes accountID.
func hasAccount(accounts []Account, accountID int64) bool {
	for _, account := range accounts {
		if account.ID == accountID {
			return true
		}
	}
	return false
}
