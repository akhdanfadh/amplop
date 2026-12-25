package connectedaccount

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"amplop/internal/mail/provider"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// tokenRenewBefore is how long before its expiry a kept access token is
// traded for a new one, amplop's choice: a margin for the step that takes
// it, which uses it for at most a page of calls, usually a minute or two
// with their retries. A call Gmail refuses as expired makes the step take
// a new one, through [AccessToken.Refused].
const tokenRenewBefore = 5 * time.Minute

// Errors [Service.Token] returns. None includes a token or email.
var (
	// ErrNeedsReconnect means Google refused the account's refresh token,
	// now or before, and provider work for it waits until the member
	// reconnects.
	ErrNeedsReconnect = errors.New("connected account needs reconnecting")
	// ErrDeactivated means the account's member is deactivated, so no
	// provider work runs for it.
	ErrDeactivated = errors.New("connected account's member is deactivated")
	// ErrTokenUnreadable means the saved refresh token cannot be decrypted,
	// e.g. its key is no longer in AMPLOP_ENCRYPTION_KEYS.
	ErrTokenUnreadable = errors.New("connected account's refresh token is unreadable")
	// ErrCredentialChanged means the account's credential changed, or the
	// account went, after it was read: storage returns it for a write
	// meant for the credential read, and [Service.Token] after a second
	// change.
	ErrCredentialChanged = errors.New("connected account's credential changed")
)

// ErrRefreshRefused means Google refused a refresh token: it was revoked,
// expired, or dropped. Google's side returns it; [Service.Token] records
// the account as needing a reconnect.
var ErrRefreshRefused = errors.New("google refused the refresh token")

// ErrRefreshFailed means Google's token endpoint failed to answer a
// refresh, e.g. during an outage, rather than refusing the token. Trying
// later may succeed.
var ErrRefreshFailed = errors.New("google failed to refresh the token")

// AccountStopped reports whether err, from [Service.Token] or
// [Service.AfterRefusal], means that provider work for the account has
// stopped: the account is gone, its member is deactivated, or only the member
// can reconnect it. Whoever runs amplop has nothing to do then, so code that
// logs err as a warning otherwise logs these at info, or not at all.
// [ErrTokenUnreadable] stops the work too, but whoever runs amplop has to
// mend it, so it is not one.
func AccountStopped(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrDeactivated) || errors.Is(err, ErrNeedsReconnect)
}

// AccessToken is a short-lived token for one account's Gmail, about an
// hour at Google. It is never stored. It prints and logs as a placeholder,
// and encoders refuse it, as its [sensitive.Text] does.
type AccessToken struct {
	text sensitive.Text
	// keptBy is the [Service] that handed the token out and keeps it, nil
	// for one from [NewAccessToken].
	keptBy *keeper
}

// keeper is the [Service] keeping an access token for account accountID.
type keeper struct {
	service   *Service
	accountID int64
}

// NewAccessToken returns value as an access token no [Service] keeps.
func NewAccessToken(value string) AccessToken {
	return AccessToken{text: sensitive.NewText(value)}
}

// Reveal returns the token itself, for the request that carries it.
func (t AccessToken) Reveal() string {
	return t.text.Reveal()
}

// IsZero reports whether t holds no token, e.g. before a step took one.
func (t AccessToken) IsZero() bool {
	return t.text.IsZero()
}

// Format writes the placeholder for every verb, as [sensitive.Text.Format]
// does. It implements [fmt.Formatter].
func (t AccessToken) Format(f fmt.State, verb rune) {
	t.text.Format(f, verb)
}

// LogValue returns the placeholder, as [sensitive.Text.LogValue] does. It
// implements [slog.LogValuer].
func (t AccessToken) LogValue() slog.Value {
	return t.text.LogValue()
}

// MarshalText returns an error, as [sensitive.Text.MarshalText] does, so
// JSON and every other encoder that asks for text refuses the token, e.g.
// in a job step's saved output. It implements [encoding.TextMarshaler].
func (t AccessToken) MarshalText() ([]byte, error) {
	return t.text.MarshalText()
}

// Refused tells the [Service] that handed t out that the provider refused
// it, e.g. after the member revoked amplop's access at Google, so its next
// [Service.Token] for the account trades the refresh token again rather
// than handing t out. It does nothing for a token from [NewAccessToken].
//
// DESIGN: the provider's client calls it where it sees the refusal, so no
// feature that calls the provider has to.
func (t AccessToken) Refused() {
	if t.keptBy != nil {
		t.keptBy.service.refused(t.keptBy.accountID, t)
	}
}

// Renewal is what Google returns for a refresh token.
type Renewal struct {
	AccessToken AccessToken
	// Expiry is when the access token stops working; zero when Google did
	// not say.
	Expiry time.Time
	// RefreshToken replaces the saved one; zero when Google keeps it.
	RefreshToken sensitive.Text
}

// AccessState is what [Service.Token] reads about an account before calling
// Google.
type AccessState struct {
	UserID     memberid.ID
	Credential encryption.Sealed
	// NeedsReconnect is whether Google has refused the saved refresh token.
	NeedsReconnect bool
	// Deactivated is whether the account's member is deactivated.
	Deactivated bool
}

// keptToken is an access token [Service] hands out again, with when it
// expires and the sealed refresh token it was traded for.
type keptToken struct {
	token      AccessToken
	expiry     time.Time
	credential encryption.Sealed
}

// Token returns an access token for account accountID's Gmail: one it traded at
// Google for the saved refresh token before, while that token is still saved
// and more than tokenRenewBefore remains of it, or else a new one. A job takes
// one in each step that calls Gmail. Its checks hold when it last reads the
// account, just before returning; a job that must not act for an account gone
// or a member deactivated since checks again where it acts.
//
// It returns [provider.ErrNotConfigured] without credentials, [ErrNotFound]
// when the account is gone, [ErrDeactivated], [ErrNeedsReconnect] when
// Google refuses the refresh token, now or before, [ErrTokenUnreadable],
// [ErrCredentialChanged] when the credential changed twice while this call
// held it, an error wrapping [provider.ErrOwnStepOutOfTime] when a provider
// budget on ctx ran out in a step of its own, an error wrapping
// [ErrRefreshFailed] when Google's token endpoint failed, and any other
// error, e.g. storage's, as a failure that may pass.
//
// DESIGN: a refresh token Google replaces is left alone at Google, not revoked:
// revoking it would end the grant the replacement belongs to.
func (s *Service) Token(ctx context.Context, accountID int64) (AccessToken, error) {
	connector, err := s.configured()
	if err != nil {
		return AccessToken{}, err
	}
	token, err := s.token(ctx, connector, accountID)
	// A credential that changed while this call held it, by a reconnect or
	// another job's replacement, is read again once: the new one may work
	// where the old did not.
	if errors.Is(err, ErrCredentialChanged) {
		token, err = s.token(ctx, connector, accountID)
	}
	// Every step but the trade at Google is amplop's own, and a trade that
	// failed has its name, so here the steps a spent provider budget ended
	// are told apart.
	if !errors.Is(err, ErrRefreshFailed) {
		err = provider.OwnStepOutOfTimeIfSpent(ctx, err)
	}
	return token, err
}

// AfterRefusal returns err, from a provider call made with a token
// [Service.Token] handed out for account accountID, as it is unless it
// wraps [provider.ErrAccessTokenRefused]. For a refused token it calls
// [Service.Token] once more, which no longer hands that token out, since
// the connector has called [AccessToken.Refused], and returns that call's
// error, e.g. [ErrNeedsReconnect] once the member removed amplop's access,
// [ErrNotFound] once the account was disconnected, or storage's. When
// Token hands out another token, the account is as it was, and
// AfterRefusal returns err: asking again may work.
//
// DESIGN: the call is not made again with the new token. A second run of
// a change that stopped part way can report success for what it did not
// finish, e.g. a label renamed before the labels inside it. And a token
// cannot expire in a member's request, which is far shorter than
// tokenRenewBefore; only a job's long step meets an expired one, and the
// job repeats it.
func (s *Service) AfterRefusal(ctx context.Context, accountID int64, err error) error {
	if !errors.Is(err, provider.ErrAccessTokenRefused) {
		return err
	}
	if _, tokenErr := s.Token(ctx, accountID); tokenErr != nil {
		return tokenErr
	}
	return err
}

// forget drops the access token kept for account accountID.
func (s *Service) forget(accountID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.kept, accountID)
}

// refused drops the access token kept for account accountID if it is
// still token, which the provider refused; a newer one traded since stays.
func (s *Service) refused(accountID int64, token AccessToken) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if kept, ok := s.kept[accountID]; ok && kept.token.Reveal() == token.Reveal() {
		delete(s.kept, accountID)
	}
}

// token is one attempt of [Service.Token] through connector, returning
// [ErrCredentialChanged] when the credential it read changed before it
// could write.
func (s *Service) token(ctx context.Context, connector Connector, accountID int64) (AccessToken, error) {
	// 1. Read the account, and stop before Google for one whose provider
	// work has stopped, dropping any token kept for it.
	state, err := s.read(ctx, accountID)
	if AccountStopped(err) {
		s.forget(accountID)
	}
	if err != nil {
		return AccessToken{}, err
	}

	// 2. Open the refresh token. An unreadable one is not recorded as
	// needing a reconnect: a worker started with a wrong key list would
	// mark every account.
	refreshToken, err := s.open(state.UserID, accountID, state.Credential)
	if err != nil {
		return AccessToken{}, err
	}

	// 3. Hand out the token kept for this credential while it lasts. A
	// reconnect or a replacement saved other bytes, so it is traded anew.
	if token, ok := s.keptFor(accountID, state.Credential); ok {
		return token, nil
	}

	// 4. Trade it at Google. A refusal is recorded only against the token
	// refused: one a reconnect saved meanwhile has not been tried.
	renewal, err := connector.Refresh(ctx, refreshToken)
	if errors.Is(err, ErrRefreshRefused) {
		if err := s.storage.MarkConnectedAccountReconnect(ctx, accountID, state.Credential, s.now().UTC()); err != nil {
			return AccessToken{}, err
		}
		return AccessToken{}, ErrNeedsReconnect
	}
	if err != nil {
		return AccessToken{}, fmt.Errorf("%w: %w", ErrRefreshFailed, err)
	}

	// 5. Save a replacement before the access token is used, so the old
	// refresh token is dropped only once the new one is stored.
	saved := state.Credential
	if !renewal.RefreshToken.IsZero() {
		next := s.seal(state.UserID, accountID, renewal.RefreshToken)
		if err := s.storage.ReplaceConnectedAccountToken(ctx, accountID, saved, next); err != nil {
			return AccessToken{}, err
		}
		saved = next
	}

	// 6. Read the account again, so a disconnect, deactivation, or refusal
	// while Google answered stops the job too, and a credential changed
	// meanwhile is read again.
	latest, err := s.read(ctx, accountID)
	if err != nil {
		return AccessToken{}, err
	}
	if !latest.Credential.Equal(saved) {
		return AccessToken{}, ErrCredentialChanged
	}

	// 7. Keep it for the next calls, under the credential now saved, as a
	// token that can report its refusal.
	renewal.AccessToken.keptBy = &keeper{service: s, accountID: accountID}
	s.keep(accountID, renewal, saved)
	return renewal.AccessToken, nil
}

// keptFor returns the access token kept for account accountID if it was
// traded for credential, the sealed refresh token, and more than
// tokenRenewBefore remains of it.
func (s *Service) keptFor(accountID int64, credential encryption.Sealed) (AccessToken, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept, ok := s.kept[accountID]
	if !ok || !kept.credential.Equal(credential) || !s.now().Before(kept.expiry.Add(-tokenRenewBefore)) {
		return AccessToken{}, false
	}
	return kept.token, true
}

// keep keeps renewal's access token for account accountID, traded for
// credential, the sealed refresh token, unless Google gave no expiry, and
// drops the expired tokens of other accounts, e.g. one disconnected since.
func (s *Service) keep(accountID int64, renewal Renewal, credential encryption.Sealed) {
	if renewal.Expiry.IsZero() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, kept := range s.kept {
		if !now.Before(kept.expiry) {
			delete(s.kept, id)
		}
	}
	s.kept[accountID] = keptToken{token: renewal.AccessToken, expiry: renewal.Expiry, credential: credential}
}

// read returns account accountID's state. It returns [ErrNotFound],
// [ErrDeactivated], or [ErrNeedsReconnect] when provider work for it has
// stopped.
func (s *Service) read(ctx context.Context, accountID int64) (AccessState, error) {
	state, err := s.storage.ReadConnectedAccountAccess(ctx, accountID)
	if err != nil {
		return AccessState{}, err
	}
	switch {
	case state.Deactivated:
		return AccessState{}, ErrDeactivated
	case state.NeedsReconnect:
		return AccessState{}, ErrNeedsReconnect
	}
	return state, nil
}
