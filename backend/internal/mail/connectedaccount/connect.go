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

// StateLifetime is how long a member has to finish at Google: long enough to
// sign in and read the consent page, short enough that a stray link soon
// stops working.
const StateLifetime = 10 * time.Minute

// MaxUnfinishedStarts is how many starts a member may leave unfinished at
// once.
const MaxUnfinishedStarts = 5

// startLimit bounds a member's unfinished starts: a finished flow deletes
// its state, so only abandoned ones count, and each counts until it
// expires. amplop's choice, so one member cannot fill the table between
// cleanups. Only the member can use it up.
var startLimit = attemptlimit.Limit{Window: StateLifetime, Max: MaxUnfinishedStarts}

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
	// ErrGrantFailed means Google did not answer, refused, or answered with
	// something amplop cannot use, for a reason the member cannot fix.
	ErrGrantFailed = errors.New("google gave no usable grant")
	// ErrStartThrottled means the member has too many unfinished starts.
	ErrStartThrottled = errors.New("too many unfinished gmail connections")
	// ErrSessionEnded means the session that started a connect ended before
	// its state was saved.
	ErrSessionEnded = errors.New("the session ended before the connect started")
)

// errNoSession means a connect was started without a session.
var errNoSession = errors.New("no session")

// The answers from Google that end the flow with [ErrGrantFailed].
var (
	errAuthorization  = fmt.Errorf("%w: it refused the authorization request", ErrGrantFailed)
	errNoCode         = fmt.Errorf("%w: the callback has no code", ErrGrantFailed)
	errNoGrantToken   = fmt.Errorf("%w: it sent no refresh token", ErrGrantFailed)
	errProfileMailbox = fmt.Errorf("%w: the gmail profile is for another mailbox", ErrGrantFailed)
	errGoogleEmail    = fmt.Errorf("%w: it sent an email amplop cannot store", ErrGrantFailed)
)

// Grant is what Google returns for an authorization code, as the connector
// read and checked it.
type Grant struct {
	// RefreshToken is zero when Google sent none.
	RefreshToken sensitive.Text
	// AccessToken is used once, to check the mailbox.
	AccessToken AccessToken
	// Identity comes from the ID token in the same response.
	Identity      Identity
	EmailVerified bool
	// GmailGranted is whether the member left Gmail access ticked.
	GmailGranted bool
}

// String returns g's subject and checks, without its tokens and its email,
// so printing a grant with %v, %+v, or %s shows no address; %#v prints
// its fields, the identity's email among them.
func (g Grant) String() string {
	return fmt.Sprintf("Grant{Subject: %q, EmailVerified: %t, GmailGranted: %t}", g.Identity.Subject, g.EmailVerified, g.GmailGranted)
}

// Profile is the Gmail mailbox an access token reaches.
type Profile struct {
	Email string
}

// ConnectState is one start of the flow, saved until its callback.
type ConnectState struct {
	StateHash [sha256.Size]byte
	UserID    memberid.ID
	SessionID uuid.UUID
	// AccountID is the account to reconnect; 0 connects a new one.
	AccountID    int64
	CodeVerifier sensitive.Text
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

// NewConnectState is a state to save, before it has its member, session,
// and account: storage saves it for the ones it locked.
type NewConnectState struct {
	StateHash    [sha256.Size]byte
	CodeVerifier sensitive.Text
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

// Callback is what Google's redirect brings back: the state, and either a
// code or an error.
type Callback struct {
	State sensitive.Text
	Code  sensitive.Text
	Error string
}

// Start saves a new state for userID's session sessionID and returns the
// address of Google's consent page. accountID names the account to
// reconnect, or is 0 to connect a new one. It returns
// [provider.ErrNotConfigured] without credentials, [ErrNotFound] when
// userID has no account accountID, an [*attemptlimit.Error] wrapping
// [ErrStartThrottled] when userID has too many unfinished starts, and,
// when either happened since the session was checked, [ErrDeactivated] for
// a deactivated userID or [ErrSessionEnded] for an ended session.
func (s *Service) Start(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, accountID int64) (string, error) {
	connector, err := s.configured()
	if err != nil {
		return "", err
	}
	if sessionID == (uuid.UUID{}) {
		return "", errNoSession
	}

	// Save the state before the member can use it, unless the member has
	// too many unfinished starts. The verifier is a second random secret:
	// base64url is a valid PKCE verifier.
	state, stateHash := randomsecret.New()
	verifier, _ := randomsecret.New()
	err = s.storage.InsertConnectState(ctx, userID, sessionID, accountID, func(started []time.Time) (NewConnectState, error) {
		// Read under the locks, so a start that waited counts from now.
		now := s.now().UTC()
		if wait := attemptlimit.Wait(started, now, startLimit); wait > 0 {
			return NewConnectState{}, &attemptlimit.Error{Err: ErrStartThrottled, Wait: wait}
		}
		return NewConnectState{
			StateHash:    stateHash,
			CodeVerifier: verifier,
			CreatedAt:    now,
			ExpiresAt:    now.Add(StateLifetime),
		}, nil
	})
	if err != nil {
		return "", err
	}
	return connector.AuthCodeURL(state, verifier), nil
}

// Finish ends the flow userID's session sessionID started with callback's
// state: it trades the code for a grant, checks it and the mailbox, and
// connects or reconnects the account, which it returns. The state works
// once, whatever the outcome. A callback without a session gives the zero
// userID, whose state check fails.
//
// It returns [provider.ErrNotConfigured] without credentials, before it
// takes the state, [ErrStateInvalid], [ErrCancelled], [ErrGmailNotGranted],
// [ErrEmailNotVerified], [ErrNoGmail], [ErrAlreadyConnected],
// [ErrDifferentAccount], [ErrNotFound] when the reconnected account went
// in the moment before the save, or an error wrapping [ErrGrantFailed]; any
// other error is ctx's own end, or a failure on amplop's side, e.g.
// storage's.
//
// DESIGN: a grant that is not saved is left alone at Google, not revoked.
// Revoking any token ends the Google account's whole grant to amplop's
// Google project, which another connection of the same account in the
// instance may be using.
func (s *Service) Finish(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, callback Callback) (Account, error) {
	connector, err := s.configured()
	if err != nil {
		return Account{}, err
	}

	// 1. Take the state, so it cannot be used again whatever follows.
	hash, err := randomsecret.Hash(callback.State)
	if err != nil {
		return Account{}, ErrStateInvalid
	}
	state, err := s.storage.DeleteConnectState(ctx, hash)
	if err != nil {
		return Account{}, err
	}

	// 2. Refuse a state another session started, or one that expired, before
	// anything reaches Google: the code may be someone else's.
	if err := checkState(state, userID, sessionID, s.now()); err != nil {
		return Account{}, err
	}

	// 3. Refuse what Google refused, before trading a code that is not there.
	switch {
	case callback.Error == errorAccessDenied:
		return Account{}, ErrCancelled
	case callback.Error != "":
		return Account{}, errAuthorization
	case callback.Code.IsZero():
		return Account{}, errNoCode
	}

	// 4. Trade the code. Only this state holds the verifier, so a code taken
	// from someone else's browser is useless here.
	grant, err := connector.Exchange(ctx, callback.Code, state.CodeVerifier)
	if err != nil {
		return Account{}, grantFailure(ctx, "exchange code", err)
	}

	// 5. Refuse a grant amplop cannot use before spending a Gmail call on it.
	if err := validateGrant(grant); err != nil {
		return Account{}, err
	}

	// 6. Confirm that the token reaches the Google account's own mailbox
	// before saving it.
	if err := validateMailbox(ctx, connector, grant); err != nil {
		return Account{}, err
	}

	// 7. Save the account, or replace the reconnected one's token.
	account, err := s.save(ctx, userID, state.AccountID, grant)
	if errors.Is(err, emailaddress.ErrInvalid) {
		// The email came from Google; the member typed nothing to fix.
		return Account{}, errGoogleEmail
	}
	return account, err
}

// grantFailure returns err, which call, e.g. "exchange code", met at Google,
// as one that wraps [ErrGrantFailed], unless err is the end of ctx, the
// request's, of which Google is no cause. A call's own timeout, while the
// request still has time, is Google's.
func grantFailure(ctx context.Context, call string, err error) error {
	if ended := ctx.Err(); ended != nil && errors.Is(err, ended) {
		return fmt.Errorf("%s: %w", call, err)
	}
	return fmt.Errorf("%w: %s: %w", ErrGrantFailed, call, err)
}

// validateGrant returns nil when grant is one amplop can use, and the reason
// it cannot otherwise: no refresh token, [ErrGmailNotGranted], or
// [ErrEmailNotVerified].
func validateGrant(grant Grant) error {
	switch {
	// Jobs reach Gmail later only with a refresh token, which Google sends
	// for offline access with the consent prompt.
	case grant.RefreshToken.IsZero():
		return errNoGrantToken
	// Google's granular consent lets the member untick Gmail access.
	case !grant.GmailGranted:
		return ErrGmailNotGranted
	// amplop's choice: the member never types the email, so it must be one
	// Google vouches for.
	case !grant.EmailVerified:
		return ErrEmailNotVerified
	}
	return nil
}

// save connects grant as a new account of userID, or, when accountID is not
// 0, reconnects that account with it, and returns the account.
func (s *Service) save(ctx context.Context, userID memberid.ID, accountID int64, grant Grant) (Account, error) {
	if accountID == 0 {
		return s.connect(ctx, userID, grant.Identity, grant.RefreshToken)
	}
	return s.reconnect(ctx, userID, accountID, grant.Identity, grant.RefreshToken)
}

// validateMailbox returns nil when grant's access token reaches the Gmail
// mailbox of grant's identity through connector, and an error otherwise.
func validateMailbox(ctx context.Context, connector Connector, grant Grant) error {
	profile, err := connector.Profile(ctx, grant.AccessToken)
	if errors.Is(err, ErrNoGmail) {
		return ErrNoGmail
	}
	if err != nil {
		return grantFailure(ctx, "read gmail profile", err)
	}
	return validateProfile(grant.Identity, profile)
}

// validateProfile returns nil when profile's mailbox is identity's email, as
// [emailaddress.Parse] spells both, so letter case Gmail and the ID token
// write differently does not count; it returns an error otherwise.
func validateProfile(identity Identity, profile Profile) error {
	mailbox, mailboxErr := emailaddress.Parse(profile.Email)
	tokenEmail, tokenErr := emailaddress.Parse(identity.Email)
	if mailboxErr != nil || tokenErr != nil {
		return errGoogleEmail
	}
	// amplop's choice: the account is saved under the ID token's identity,
	// so the mailbox its token reaches must be that identity's.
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
