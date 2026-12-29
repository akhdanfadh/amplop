// Package connectedaccount owns the mail accounts members connect and the access tokens their mailbox calls take.
package connectedaccount

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"amplop/internal/mail/provider"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// Errors a caller shows the member. None includes an email, subject, or
// token.
var (
	// ErrAlreadyConnected means the member has already connected this
	// Google account.
	ErrAlreadyConnected = errors.New("this Google account is already connected")
	// ErrNotFound means the member has no account with that ID, including
	// one another member connected.
	ErrNotFound = errors.New("connected account not found")
	// ErrDifferentAccount means a reconnect signed in to another Google
	// account than the one being reconnected.
	ErrDifferentAccount = errors.New("reconnected with a different Google account")
	// ErrNameTooLong means an account's name is longer than
	// [MaxNameLength] characters.
	ErrNameTooLong = errors.New("account name too long")
	// ErrNameInvalid means an account's name holds a control character or
	// another line break.
	ErrNameInvalid = errors.New("account name has a control character")
)

// MaxNameLength is the most characters an account's name may have:
// amplop's choice, enough for a name beside the address in the sidebar.
const MaxNameLength = 64

// Identity is a Google account as Google's side of the flow read it from an
// ID token: Google's lasting ID for it and its email.
type Identity struct {
	Subject string
	Email   string
}

// Status says whether amplop can use an account's permission at Google now.
type Status string

const (
	// StatusUsable is an account whose saved refresh token opens and that
	// Google has not refused.
	StatusUsable Status = "usable"
	// StatusNeedsReconnect is an account whose refresh token Google refused;
	// [Account.NeedsReconnectSince] says when.
	StatusNeedsReconnect Status = "needs-reconnect"
	// StatusTokenUnreadable is an account whose saved refresh token no
	// configured key opens. It is worked out at each read, not saved, so
	// restoring the key makes the account usable again.
	StatusTokenUnreadable Status = "token-unreadable"
)

// Account is a connected account as members see it. It never carries the
// refresh token.
type Account struct {
	ID       int64
	UserID   memberid.ID
	Provider provider.Name
	Email    string
	// Subject is the provider's sub, which stays the same for the account's
	// life.
	Subject string
	// NeedsReconnectSince is when the provider refused the refresh token;
	// nil when it last accepted it.
	NeedsReconnectSince *time.Time
	CreatedAt           time.Time
	// Status is whether amplop can use the account now, as [Service] read it.
	Status Status
	// Name is what the member calls the account, shown instead of its
	// address; empty until they choose one.
	Name string
	// Color is the account's mark, 1 to 8, one of the account colours of
	// web/DESIGN.md. [Storage] gives a new account the lowest the member's
	// other accounts use least.
	Color int
}

// Action is something a member can ask of one of their connected accounts.
type Action string

// The actions, each with what it does; [Actions] lists them all.
const (
	ActionSync       Action = "sync"        // sync it now
	ActionSend       Action = "send"        // send messages from it
	ActionChangeMail Action = "change-mail" // change its mail: conversations and labels
	ActionReconnect  Action = "reconnect"   // give amplop its permission again
	ActionRename     Action = "rename"      // set or clear its name
	ActionDisconnect Action = "disconnect"  // delete it from amplop
)

// Actions are every [Action], in the order the API lists them.
var Actions = []Action{ActionSync, ActionSend, ActionChangeMail, ActionReconnect, ActionRename, ActionDisconnect}

// AllowedActions returns the actions accepted for a now; offered says
// whether its provider can be connected, i.e. an administrator set up its
// client. Syncing needs the provider and a permission the provider still
// accepts; sending and changing its mail need the provider and a usable
// [Account.Status]; reconnecting needs the provider; renaming and
// disconnecting are always accepted.
//
// DESIGN: The services refuse the rest: mailsync refuses a sync while
// [Account.NeedsReconnectSince] is set, outgoingmessage refuses a send
// from an account whose permission the provider refused or no key opens,
// conversation actions and label changes refuse an account by the same
// rule, and a sync, send, mail change, or reconnect is refused with
// [provider.ErrNotConfigured] when no client is configured. An unreadable
// token still syncs: the sync records why it failed, which the account's
// sync shows.
func (a Account) AllowedActions(offered bool) []Action {
	actions := make([]Action, 0, len(Actions))
	if offered && a.NeedsReconnectSince == nil {
		actions = append(actions, ActionSync)
	}
	if offered && a.Status == StatusUsable {
		actions = append(actions, ActionSend, ActionChangeMail)
	}
	if offered {
		actions = append(actions, ActionReconnect)
	}
	return append(actions, ActionRename, ActionDisconnect)
}

// StoredAccount is an account with its sealed refresh token, as storage
// keeps it.
type StoredAccount struct {
	Account
	Credential encryption.Sealed
}

// NewAccount is an account to save, before it has an ID.
type NewAccount struct {
	UserID    memberid.ID
	Provider  provider.Name
	Email     string
	Subject   string
	CreatedAt time.Time // when it is connected
}

// Reconnection is what a reconnect replaces: the email Google now reports
// and the new refresh token.
type Reconnection struct {
	Email      string
	Credential encryption.Sealed
}

// Service applies the rules for connected accounts: the connect flow, the
// accounts it saves, the access tokens the jobs that call Gmail take for
// them, and what a disconnect leaves to do.
//
// DESIGN: Each account's access token is kept in memory and handed out again
// until shortly before it expires, while every call still reads the account:
// a schedule that checks every account each minute would otherwise trade
// every refresh token at Google each minute. It is never stored. So a
// process builds one Service, which every feature that calls Gmail takes.
type Service struct {
	storage   Storage
	keys      *encryption.Keyring
	connector Connector
	now       func() time.Time

	mu   sync.Mutex
	kept map[int64]keptToken
}

// New returns the service given storage, the keys that seal refresh tokens
// and open them, the provider's connector, and the clock that dates
// connects and expiries.
func New(storage Storage, keys *encryption.Keyring, connector Connector, now func() time.Time) *Service {
	return &Service{storage: storage, keys: keys, connector: connector, now: now, kept: make(map[int64]keptToken)}
}

// Offers reports whether accounts of name can be connected and used, i.e.
// an administrator set up the provider's client.
//
// DESIGN: the answer is about the provider and no account, but it comes
// from the provider's client, which only this feature's [Connector] asks,
// so the features ask here (#29 tracks where the question lives).
func (s *Service) Offers(name provider.Name) bool {
	return name == provider.Gmail && s.connector.Configured()
}

// AllowedActions returns the actions accepted for account now, as
// [Account.AllowedActions] decides them with whether its provider is
// offered.
func (s *Service) AllowedActions(account Account) []Action {
	return account.AllowedActions(s.Offers(account.Provider))
}

// configured returns the connector, or [provider.ErrNotConfigured] when it
// has no credentials.
//
// DESIGN: every method that reaches the provider takes the connector from
// here, so none calls it unchecked: a client built without credentials
// still points at Google's real hosts.
func (s *Service) configured() (Connector, error) {
	if !s.connector.Configured() {
		return nil, provider.ErrNotConfigured
	}
	return s.connector, nil
}

// connect saves identity as a new Gmail account of userID, with
// refreshToken sealed, and returns it. It returns [ErrAlreadyConnected] when
// userID has already connected identity.Subject's Gmail, and
// [emailaddress.ErrInvalid] for an invalid email.
func (s *Service) connect(ctx context.Context, userID memberid.ID, identity Identity, refreshToken sensitive.Text) (Account, error) {
	// 1. Refuse an email that cannot be saved before any storage.
	email, err := emailaddress.Parse(identity.Email)
	if err != nil {
		return Account{}, err
	}

	// 2. Seal the token for the ID storage gives the account, and save it.
	// A member deactivated since the callback took the state still gets the
	// account: both orders, connect then deactivate and deactivate then
	// connect, leave the same rows, and a deactivation keeps a member's mail
	// on purpose. No provider work runs for it, since [Service.Token]
	// refuses a deactivated member and the due syncs skip them. Refusing
	// would throw away amplop's only copy of a refresh token whose grant
	// stays at Google, as [Service.Finish] leaves an unsaved grant unrevoked.
	account := NewAccount{UserID: userID, Provider: provider.Gmail, Email: email, Subject: identity.Subject, CreatedAt: s.now().UTC()}
	return usable(s.storage.InsertConnectedAccount(ctx, account, func(accountID int64) encryption.Sealed {
		return s.seal(userID, accountID, refreshToken)
	}))
}

// reconnect replaces the refresh token of userID's account accountID with
// refreshToken, takes identity's email as the account's, and returns the
// account, no longer needing a reconnect. It returns [ErrNotFound] when userID
// has no such account, [ErrDifferentAccount] when identity is another Google
// account, and [emailaddress.ErrInvalid] for an invalid email.
func (s *Service) reconnect(ctx context.Context, userID memberid.ID, accountID int64, identity Identity, refreshToken sensitive.Text) (Account, error) {
	// 1. Refuse an email that cannot be saved before any storage.
	email, err := emailaddress.Parse(identity.Email)
	if err != nil {
		return Account{}, err
	}

	// 2. Seal the token before storage locks the row; the account's ID is
	// already known.
	credential := s.seal(userID, accountID, refreshToken)

	// 3. Under the lock, refuse another Google account, and replace. A
	// member deactivated meanwhile keeps the new token, for the reasons
	// [Service.connect] gives.
	return usable(s.storage.UpdateConnectedAccount(ctx, userID, accountID, func(current Account) (Reconnection, error) {
		// Another Google account's token would read and send another
		// mailbox under this account's name and history.
		if current.Subject != identity.Subject {
			return Reconnection{}, ErrDifferentAccount
		}
		return Reconnection{Email: email, Credential: credential}, nil
	}))
}

// List returns userID's accounts, oldest first, each with its status now.
func (s *Service) List(ctx context.Context, userID memberid.ID) ([]Account, error) {
	stored, err := s.storage.ListConnectedAccounts(ctx, userID)
	if err != nil {
		return nil, err
	}
	accounts := make([]Account, 0, len(stored))
	for _, account := range stored {
		accounts = append(accounts, s.withStatus(account))
	}
	return accounts, nil
}

// Rename sets the name of userID's account accountID to name without its
// leading and trailing white space, or clears it when that leaves nothing,
// and returns the account. It returns [ErrNameTooLong] past
// [MaxNameLength] characters, [ErrNameInvalid] for a control character or
// line break, and [ErrNotFound] when userID has no such account.
func (s *Service) Rename(ctx context.Context, userID memberid.ID, accountID int64, name string) (Account, error) {
	parsed, err := parseName(name)
	if err != nil {
		return Account{}, err
	}
	stored, err := s.storage.RenameConnectedAccount(ctx, userID, accountID, parsed)
	if err != nil {
		return Account{}, err
	}
	return s.withStatus(stored), nil
}

// parseName returns name without its leading and trailing white space,
// empty to clear a name. It returns [ErrNameTooLong] past [MaxNameLength]
// characters, and [ErrNameInvalid] for a control character or a Unicode
// line or paragraph separator, which would break the line it is shown on.
func parseName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > MaxNameLength {
		return "", ErrNameTooLong
	}
	if strings.ContainsFunc(name, breaksLine) {
		return "", ErrNameInvalid
	}
	return name, nil
}

// breaksLine reports whether r is a control character, e.g. a line feed,
// or a Unicode line or paragraph separator, U+2028 or U+2029.
func breaksLine(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
}

// Disconnect deletes userID's account accountID with its credential, which a
// job then revokes at Google ([Service.Revoke]) unless Google had refused it
// and no key opens it, and returns the deleted account with the status it
// had. It returns [ErrNotFound] when userID has no such account.
func (s *Service) Disconnect(ctx context.Context, userID memberid.ID, accountID int64) (Account, error) {
	deleted, err := s.storage.DeleteConnectedAccount(ctx, userID, accountID, func(account StoredAccount) bool {
		// A start asks for no key of a refused account's token, but for that
		// of every removal ([Service.StoredSecrets]). So a refused token no
		// key opens is not kept: a member's disconnect could otherwise stop
		// the next start. Any other is the job's to judge, which may run on
		// a copy with more keys.
		return account.NeedsReconnectSince == nil || s.CheckToken(account.UserID, account.ID, account.Credential) == nil
	})
	if err != nil {
		return Account{}, err
	}
	return s.withStatus(deleted), nil
}

// CheckToken returns [ErrTokenUnreadable] when no configured key opens
// credential, the sealed refresh token of userID's account accountID, and
// nil when one does.
func (s *Service) CheckToken(userID memberid.ID, accountID int64, credential encryption.Sealed) error {
	_, err := s.open(userID, accountID, credential)
	return err
}

// withStatus returns stored's account with its status: needing a reconnect
// once Google refused its token, else whether a configured key opens it.
func (s *Service) withStatus(stored StoredAccount) Account {
	account := stored.Account
	switch {
	case account.NeedsReconnectSince != nil:
		account.Status = StatusNeedsReconnect
	case s.CheckToken(account.UserID, account.ID, stored.Credential) != nil:
		account.Status = StatusTokenUnreadable
	default:
		account.Status = StatusUsable
	}
	return account
}

// usable returns account, just saved with a newly sealed refresh token, as
// usable, and err as is.
func usable(account Account, err error) (Account, error) {
	if err != nil {
		return Account{}, err
	}
	account.Status = StatusUsable
	return account, nil
}

// seal returns refreshToken sealed for userID's account accountID.
func (s *Service) seal(userID memberid.ID, accountID int64, refreshToken sensitive.Text) encryption.Sealed {
	return s.keys.Seal(refreshToken, tokenOwner(userID, accountID))
}

// open returns credential, the sealed refresh token of userID's account
// accountID, opened, or an error wrapping [ErrTokenUnreadable].
func (s *Service) open(userID memberid.ID, accountID int64, credential encryption.Sealed) (sensitive.Text, error) {
	token, err := s.keys.Open(credential, tokenOwner(userID, accountID))
	if err != nil {
		return sensitive.Text{}, fmt.Errorf("%w: %w", ErrTokenUnreadable, err)
	}
	return token, nil
}

// tokenOwner returns the owner that binds a sealed refresh token to its user,
// its account, and its kind of credential.
//
// NOTE: A ciphertext copied to another account or user fails to decrypt.
// Changing the format makes every stored refresh token unreadable.
func tokenOwner(userID memberid.ID, accountID int64) string {
	// The number is written here rather than through fmt, so the bytes do
	// not depend on how a memberid.ID prints.
	return "connected-account:" + strconv.FormatInt(userID.Int64(), 10) + ":" + strconv.FormatInt(accountID, 10) + ":google-refresh-token"
}
