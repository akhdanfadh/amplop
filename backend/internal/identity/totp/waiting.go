package totp

import (
	"context"
	"crypto/sha256"
	"strconv"
	"strings"
	"time"

	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// displayCopySeparator stands between the codes of a display copy. No code
// holds one (backupAlphabet).
const displayCopySeparator = "\n"

// waitingSet is a new backup-code set ready to wait: the codes to show, their
// hashes, a one-time token with its hash, and, once sealed, a display copy.
type waitingSet struct {
	set        backupCodes
	sealedCopy encryption.Sealed
	token      sensitive.Text
	tokenHash  [sha256.Size]byte
}

// newWaitingSet makes a set of backup codes, taking each hash's memory from
// budget, and the token that activates them. It returns the context's error
// if ctx ends while waiting to hash.
func newWaitingSet(ctx context.Context, budget *passwordhash.Budget) (waitingSet, error) {
	set, err := newBackupCodes(ctx, budget)
	if err != nil {
		return waitingSet{}, err
	}
	token, tokenHash := randomsecret.New()
	return waitingSet{set: set, token: token, tokenHash: tokenHash}, nil
}

// sealCopy seals a display copy of the codes, bound to userID, so an
// enrollment's codes can be shown again until the member says they saved
// them.
//
// DESIGN: the copy is encrypted like the authenticator secret and deleted
// when the set becomes active, so active codes are only ever stored hashed
// (NIST SP 800-63B, look-up secrets). A replacement set keeps no copy:
// [Service.ShowWaitingCodes] says why.
func (w *waitingSet) sealCopy(keys *encryption.Keyring, userID memberid.ID) {
	codes := make([]string, len(w.set.Codes))
	for i, code := range w.set.Codes {
		codes[i] = code.Reveal()
	}
	w.sealedCopy = keys.Seal(sensitive.NewText(strings.Join(codes, displayCopySeparator)), codesOwner(userID))
}

// waiting returns the stored form of the set, expiring at expiresAt.
func (w waitingSet) waiting(expiresAt time.Time) *Waiting {
	return &Waiting{
		Hashes:    w.set.Hashes,
		Copy:      w.sealedCopy,
		TokenHash: w.tokenHash,
		ExpiresAt: expiresAt,
	}
}

// codes returns what the member sees: the codes, the token, and expiresAt, when
// they stop waiting.
func (w waitingSet) codes(expiresAt time.Time) Codes {
	return Codes{Codes: w.set.Codes, Token: w.token, ExpiresAt: expiresAt}
}

// codesOwner binds a sealed display copy to its member, apart from the
// authenticator secret, so neither ciphertext opens as the other.
func codesOwner(userID memberid.ID) string {
	return "totp-backup-codes:" + strconv.FormatInt(userID.Int64(), 10)
}
