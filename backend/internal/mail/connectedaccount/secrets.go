package connectedaccount

import (
	"context"

	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// SealedToken is a sealed refresh token with the member and the account it
// is bound to.
type SealedToken struct {
	UserID     memberid.ID
	AccountID  int64
	Credential encryption.Sealed
}

// StoredSecrets returns, for a check of the keys, the refresh token of every
// connected account, and of every removed one that still waits to be revoked.
// It leaves out an account that needs a reconnect. It returns the storage's
// error.
func (s *Service) StoredSecrets(ctx context.Context) ([]encryption.StoredSecret, error) {
	// 1. List the accounts before the removals. A disconnect between the two
	// moves a token from the first list to the second: this order counts it
	// twice, the other not at all. An account that needs a reconnect is left
	// out, since the provider refused its token, and [Service.Token] never
	// opens it.
	accounts, err := s.storage.ListAccountTokens(ctx)
	if err != nil {
		return nil, err
	}

	// 2. List the removals.
	removals, err := s.storage.ListAccountRemovalTokens(ctx)
	if err != nil {
		return nil, err
	}

	stored := make([]encryption.StoredSecret, 0, len(accounts)+len(removals))
	for _, token := range accounts {
		stored = append(stored, encryption.StoredSecret{Kind: "connected account tokens", Owner: tokenOwner(token.UserID, token.AccountID), Sealed: token.Credential})
	}
	for _, token := range removals {
		stored = append(stored, encryption.StoredSecret{Kind: "removed account tokens", Owner: tokenOwner(token.UserID, token.AccountID), Sealed: token.Credential})
	}
	return stored, nil
}
