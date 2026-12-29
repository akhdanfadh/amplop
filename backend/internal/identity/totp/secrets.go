package totp

import (
	"context"

	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// MemberFactor is the saved factor of one member.
type MemberFactor struct {
	UserID memberid.ID
	Factor Factor
}

// MemberCopy is the sealed display copy of one member's waiting backup codes.
type MemberCopy struct {
	UserID memberid.ID
	Copy   encryption.Sealed
}

// StoredSecrets returns, for a check of the keys, every authenticator secret
// and every display copy of waiting backup codes that amplop would still
// open. It returns the storage's error.
func (s *Service) StoredSecrets(ctx context.Context) ([]encryption.StoredSecret, error) {
	now := s.now()
	factors, err := s.storage.ListTOTPFactors(ctx)
	if err != nil {
		return nil, err
	}
	copies, err := s.storage.ListTOTPWaitingCopies(ctx, now)
	if err != nil {
		return nil, err
	}

	stored := make([]encryption.StoredSecret, 0, len(factors)+len(copies))
	for _, member := range factors {
		// An expired setup stays saved for a while or for good, and must not
		// keep an old key in use.
		if CheckEnrollment(member.Factor, now) != nil {
			continue
		}
		stored = append(stored, encryption.StoredSecret{Kind: "authenticator secrets", Owner: secretOwner(member.UserID), Sealed: member.Factor.Secret})
	}
	for _, waiting := range copies {
		stored = append(stored, encryption.StoredSecret{Kind: "unconfirmed backup codes", Owner: codesOwner(waiting.UserID), Sealed: waiting.Copy})
	}
	return stored, nil
}
