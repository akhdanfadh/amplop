package connectedaccount

import (
	"context"
	"crypto/sha256"
	"time"
	"uuid"

	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// Storage keeps connected accounts, their connect states, and the tokens
// of disconnected ones.
type Storage interface {
	// InsertConnectedAccount gives account an ID, calls seal with it, and
	// saves account with the credential seal returns, its sync state,
	// waiting, and the job of its first full sync, in one transaction. It
	// returns the saved account, or [ErrAlreadyConnected] when
	// account.UserID already has account.Subject from account.Provider. Any
	// error saves nothing.
	InsertConnectedAccount(ctx context.Context, account NewAccount, seal func(accountID int64) encryption.Sealed) (Account, error)

	// UpdateConnectedAccount locks userID's account accountID, calls update
	// with it, saves the email and credential update returns, clears
	// NeedsReconnectSince, and returns the saved account, in one
	// transaction. It returns [ErrNotFound] when userID has no such account.
	// An error from update rolls back and is returned unchanged.
	UpdateConnectedAccount(ctx context.Context, userID memberid.ID, accountID int64, update func(Account) (Reconnection, error)) (Account, error)

	// ListConnectedAccounts returns userID's accounts with their
	// credentials, oldest first.
	ListConnectedAccounts(ctx context.Context, userID memberid.ID) ([]StoredAccount, error)

	// RenameConnectedAccount sets the name of userID's account accountID,
	// clearing it when empty, and returns the account with its credential,
	// or [ErrNotFound] when userID has no such account.
	RenameConnectedAccount(ctx context.Context, userID memberid.ID, accountID int64, name string) (StoredAccount, error)

	// DeleteConnectedAccount deletes userID's account accountID, calls
	// keepCredential with it, keeps its credential as a removal with the job
	// that revokes it if that returns true, and saves the jobs that delete
	// its stored content and remove its messages from the search index, in
	// one transaction. It returns the deleted account with its credential,
	// or [ErrNotFound] when userID has no such account.
	DeleteConnectedAccount(ctx context.Context, userID memberid.ID, accountID int64, keepCredential func(StoredAccount) bool) (StoredAccount, error)

	// InsertConnectState locks userID, then session sessionID, then userID's
	// account accountID unless that is 0, calls create with when each of
	// userID's saved states was created, and saves the state create returns
	// for the ones it locked, in one transaction. It returns
	// [ErrDeactivated] when userID is deactivated or gone, [ErrSessionEnded]
	// when the session is gone, and [ErrNotFound] when userID has no such
	// account. An error from create saves nothing and is returned unchanged.
	InsertConnectState(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, accountID int64, create func(started []time.Time) (NewConnectState, error)) error

	// DeleteConnectState deletes the state saved under stateHash and returns
	// it, or [ErrStateInvalid] when there is none.
	DeleteConnectState(ctx context.Context, stateHash [sha256.Size]byte) (ConnectState, error)

	// DeleteExpiredConnectStates deletes up to limit states expiring at or
	// before expiredBy, skipping states another transaction holds, and
	// returns how many it deleted.
	DeleteExpiredConnectStates(ctx context.Context, expiredBy time.Time, limit int) (int, error)

	// ReadConnectedAccountAccess returns account accountID's state, or
	// [ErrNotFound] when there is no such account.
	ReadConnectedAccountAccess(ctx context.Context, accountID int64) (AccessState, error)

	// ReplaceConnectedAccountToken saves next as account accountID's
	// credential if current's ciphertext is still the one saved. It returns
	// [ErrCredentialChanged] otherwise, including when the account went.
	ReplaceConnectedAccountToken(ctx context.Context, accountID int64, current, next encryption.Sealed) error

	// MarkConnectedAccountReconnect records at as when account accountID
	// started needing a reconnect, keeping an earlier time, if
	// current's ciphertext is still the one saved. It returns
	// [ErrCredentialChanged] otherwise, including when the account went.
	MarkConnectedAccountReconnect(ctx context.Context, accountID int64, current encryption.Sealed, at time.Time) error

	// ReadAccountRemoval returns removal removalID, or [ErrNotFound]
	// when there is none.
	ReadAccountRemoval(ctx context.Context, removalID int64) (Removal, error)

	// DeleteAccountRemoval deletes removal removalID; deleting one
	// already gone succeeds.
	DeleteAccountRemoval(ctx context.Context, removalID int64) error

	// ListAccountTokens returns the token of every member's connected
	// accounts but those that need a reconnect.
	ListAccountTokens(ctx context.Context) ([]SealedToken, error)

	// ListAccountRemovalTokens returns the token of every removal.
	ListAccountRemovalTokens(ctx context.Context) ([]SealedToken, error)
}
