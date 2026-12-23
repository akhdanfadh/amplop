package totp

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode"

	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/sensitive"
)

// BackupSetSize is how many single-use codes a backup-code set has. Product
// policy.
const BackupSetSize = 10

const (
	backupCodeLength = 10
	backupGroupSize  = 5                                 // Display as xxxxx-xxxxx for manual entry.
	backupAlphabet   = "23456789ABCDEFGHJKMNPQRSTUVWXYZ" // Omit 0/O and 1/I/L.
)

// backupCodes separates display-only plaintext from the hashes sent to storage.
// Return Codes to the member only after the operation saving Hashes commits.
type backupCodes struct {
	Codes  []sensitive.Text
	Hashes []passwordhash.Hash
}

var errBackupHash = errors.New("invalid stored backup-code hash")

// errNotCompared means verifying a backup code ended before it compared the
// code with any stored hash, so it made no guess. It comes with the error
// that ended it.
var errNotCompared = errors.New("backup code not verified")

// newBackupCodes creates distinct codes with an independently salted hash
// each, and takes each hash's memory from budget. It returns the context's
// error if ctx ends while waiting to hash.
func newBackupCodes(ctx context.Context, budget *passwordhash.Budget) (backupCodes, error) {
	var set backupCodes
	seen := make(map[string]struct{}, BackupSetSize)
	for len(set.Codes) < BackupSetSize {
		code, err := newBackupCode()
		if err != nil {
			return backupCodes{}, err
		}
		if _, exists := seen[code]; exists {
			continue
		}
		seen[code] = struct{}{}
		// A code holds about 50 random bits, below the 112 NIST asks of a
		// secret stored under a fast hash, so each is hashed like a
		// password, slowly and with its own salt: a digest to look codes up
		// by would make guessing cheap.
		// https://pages.nist.gov/800-63-4/sp800-63b.html#look-up-secret-verifiers
		hash, err := passwordhash.New(ctx, budget, sensitive.NewText(code))
		if err != nil {
			return backupCodes{}, err
		}
		set.Hashes = append(set.Hashes, hash)
		set.Codes = append(set.Codes, sensitive.NewText(code[:backupGroupSize]+"-"+code[backupGroupSize:]))
	}
	return set, nil
}

func newBackupCode() (string, error) {
	code := make([]byte, backupCodeLength)
	alphabetSize := big.NewInt(int64(len(backupAlphabet)))
	for i := range code {
		// rand.Int samples uniformly; modulo would bias a 31-symbol alphabet.
		index, err := rand.Int(rand.Reader, alphabetSize)
		if err != nil {
			return "", err
		}
		code[i] = backupAlphabet[index.Int64()]
	}
	return string(code), nil
}

func parseBackupCode(input string) (string, error) {
	code := make([]byte, 0, backupCodeLength)
	for _, char := range input {
		if char == '-' || unicode.IsSpace(char) {
			continue
		}
		if char >= 'a' && char <= 'z' {
			char -= 'a' - 'A'
		}
		if len(code) == backupCodeLength || !strings.ContainsRune(backupAlphabet, char) {
			return "", ErrInvalidCode
		}
		code = append(code, byte(char))
	}
	if len(code) != backupCodeLength {
		return "", ErrInvalidCode
	}
	return string(code), nil
}

// verifyBackupCode returns nil when input matches the hash stored, ignoring
// case, whitespace, and dashes, and [ErrInvalidCode] otherwise. A match does
// not consume the code; storage must delete its row atomically. It takes the
// hash's memory from budget and returns the context's error if ctx ends
// while waiting to verify.
func verifyBackupCode(ctx context.Context, budget *passwordhash.Budget, input string, stored passwordhash.Hash) error {
	code, err := parseBackupCode(input)
	if err != nil {
		return err
	}
	match, err := stored.Verify(ctx, budget, sensitive.NewText(code))
	if errors.Is(err, passwordhash.ErrInvalidHash) {
		return errBackupHash
	}
	if err != nil {
		return err
	}
	if !match {
		return ErrInvalidCode
	}
	return nil
}

// matchBackupCode returns the index in stored of the hash input matches,
// normalizing input as [verifyBackupCode] does. It returns [ErrInvalidCode]
// when input is malformed or matches none, and the error of
// [verifyBackupCode] for a damaged hash or a context that ends while waiting
// to verify. It takes each hash's memory from budget. An error before the
// first comparison also matches [errNotCompared].
func matchBackupCode(ctx context.Context, budget *passwordhash.Budget, input string, stored []passwordhash.Hash) (int, error) {
	// Independently salted hashes require verifying each remaining code.
	for i, hash := range stored {
		err := verifyBackupCode(ctx, budget, input, hash)
		if err == nil {
			return i, nil
		}
		if errors.Is(err, ErrInvalidCode) {
			continue
		}
		// Only an error at the first hash ends with nothing compared.
		if i == 0 {
			return 0, fmt.Errorf("%w: %w", errNotCompared, err)
		}
		return 0, err
	}
	return 0, ErrInvalidCode
}
