package connectedaccount

import (
	"context"
	"errors"
	"fmt"

	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// RevokeOutcome is what became of a disconnected account's refresh token.
type RevokeOutcome string

const (
	// RevokeRevoked means Google ended the token's grant, or no longer knew
	// the token.
	RevokeRevoked RevokeOutcome = "revoked"
	// RevokeShared means another connected account is the same Google
	// account, so the grant was left alone.
	RevokeShared RevokeOutcome = "shared"
	// RevokeUnreadable means no key opened the token, so nothing could be
	// sent to Google.
	RevokeUnreadable RevokeOutcome = "unreadable"
	// RevokeGone means the removal was already done or discarded.
	RevokeGone RevokeOutcome = "gone"
)

// Removal is what is left to do for a disconnected account after its row
// is gone: so far, revoking its refresh token, kept until a job does.
type Removal struct {
	// UserID and [Removal.AccountID] are the disconnected account's, which
	// the sealed token is bound to.
	UserID     memberid.ID
	AccountID  int64
	Credential encryption.Sealed
	// Shared is whether a connected account in the instance is the same
	// Google account.
	Shared bool
}

// Revoke revokes the token of removal removalID at Google, unless another
// connected account is the same Google account, then deletes the removal,
// for the job a disconnect saves. It returns what became of the token, or
// [provider.ErrNotConfigured] without credentials or Google's error, after
// which the removal stays for another try. Running it again after a success
// returns [RevokeGone].
//
// DESIGN: the same Google account connected by another member shares the
// grant, which revoking would end too. The check runs here rather than at the
// disconnect, so it sees connections made since. A member who connects the
// same Google account between the check and Google's answer still loses that
// connection; the window is one call to Google.
func (s *Service) Revoke(ctx context.Context, removalID int64) (RevokeOutcome, error) {
	connector, err := s.configured()
	if err != nil {
		return "", err
	}

	// 1. Read the removal; one already done leaves nothing to do.
	removal, err := s.storage.ReadAccountRemoval(ctx, removalID)
	if errors.Is(err, ErrNotFound) {
		return RevokeGone, nil
	}
	if err != nil {
		return "", err
	}

	// 2. Leave a grant another connection uses alone.
	if removal.Shared {
		return RevokeShared, s.storage.DeleteAccountRemoval(ctx, removalID)
	}

	// 3. Open the token. One that stays closed has a lost key or is damaged,
	// so the removal goes: a start refuses while a key is missing (checkSecrets
	// in internal/server), and a rotation gives every copy a new key before
	// one encrypts with it (backend/README.md, "Encryption keys").
	token, err := s.open(removal.UserID, removal.AccountID, removal.Credential)
	if err != nil {
		return RevokeUnreadable, s.storage.DeleteAccountRemoval(ctx, removalID)
	}

	// 4. Revoke it at Google before deleting, so a failure leaves the
	// removal for another try.
	if err := connector.Revoke(ctx, token); err != nil {
		return "", fmt.Errorf("revoke token: %w", err)
	}
	return RevokeRevoked, s.storage.DeleteAccountRemoval(ctx, removalID)
}

// Discard deletes removal removalID without revoking its token, for a
// job that gave up on Google: the token is left to lapse rather than kept.
func (s *Service) Discard(ctx context.Context, removalID int64) error {
	return s.storage.DeleteAccountRemoval(ctx, removalID)
}
