package totp

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/sensitive"
)

func TestNewBackupCodes(t *testing.T) {
	set, err := newBackupCodes(t.Context(), passwordhash.NewBudget(0))
	require.NoError(t, err)
	require.Len(t, set.Codes, 10)
	require.Len(t, set.Hashes, 10)
	seen := make(map[string]struct{})
	for i := range set.Codes {
		code, hash := set.Codes[i].Reveal(), set.Hashes[i].Reveal()
		require.Regexp(t, `^[2-9A-HJKMNP-Z]{5}-[2-9A-HJKMNP-Z]{5}$`, code)
		_, duplicate := seen[code]
		assert.False(t, duplicate)
		seen[code] = struct{}{}
		require.NoError(t, verifyBackupCode(t.Context(), passwordhash.NewBudget(0), code, set.Hashes[i]))
		assert.Regexp(t, `^\$argon2id\$v=19\$m=19456,t=2,p=1\$[A-Za-z0-9+/]{22}\$[A-Za-z0-9+/]{43}$`, hash)
		assert.NotContains(t, hash, strings.ReplaceAll(code, "-", ""))
	}
}

func TestParseBackupCode(t *testing.T) {
	for _, value := range []string{"ABCDE-FGHJK", "abcdefghjk", " abcde - fghjk ", "a b c d e\tf g h j k\n", "abcde\u00a0-fghjk"} {
		t.Run(value, func(t *testing.T) {
			normalized, err := parseBackupCode(value)
			require.NoError(t, err)
			assert.Equal(t, "ABCDEFGHJK", normalized)
		})
	}
}

func TestParseBackupInvalid(t *testing.T) {
	for _, value := range []string{"", "ABCDE", "ABCDEFGHJKM", "ABCDE-FGHIJ", "ABCDE-FGHLK", "ABCDE-FGHOJ", "ABCDE-FGHJ0", "ABCDE-FGHJ1", "ABCDE_FGHJK", "ABCDE-FGHJ\u212a"} {
		t.Run(value, func(t *testing.T) {
			normalized, err := parseBackupCode(value)
			require.ErrorIs(t, err, ErrInvalidCode)
			assert.Empty(t, normalized)
		})
	}
}

func TestVerifyBackupCode(t *testing.T) {
	first := hashPassword(t, "ABCDEFGHJK")
	second := hashPassword(t, "ABCDEFGHJK")
	firstParts := strings.Split(first.Reveal(), "$")
	secondParts := strings.Split(second.Reveal(), "$")
	require.Len(t, firstParts, 6)
	require.Len(t, secondParts, 6)
	assert.NotEqual(t, firstParts[4], secondParts[4])
	assert.NotEqual(t, firstParts[5], secondParts[5])
	require.NoError(t, verifyBackupCode(t.Context(), passwordhash.NewBudget(0), " abcde - fghjk ", first))
	require.ErrorIs(t, verifyBackupCode(t.Context(), passwordhash.NewBudget(0), "ABCDE-FGHJM", first), ErrInvalidCode)
	require.ErrorIs(t, verifyBackupCode(t.Context(), passwordhash.NewBudget(0), "invalid-code", first), ErrInvalidCode)
}

func TestVerifyBackupHashInvalid(t *testing.T) {
	valid := hashPassword(t, "ABCDEFGHJK").Reveal()
	for _, encoded := range []string{
		"",
		"private-hash",
		strings.Replace(valid, "argon2id", "argon2i", 1),
		strings.Replace(valid, "m=19456", "m=262145", 1),
		valid + "\n",
	} {
		t.Run(encoded, func(t *testing.T) {
			err := verifyBackupCode(t.Context(), passwordhash.NewBudget(0), "ABCDE-FGHJK", passwordhash.From(encoded))
			require.ErrorIs(t, err, errBackupHash)
			assert.NotContains(t, err.Error(), "ABCDEFGHJK")
			assert.NotContains(t, err.Error(), "private-hash")
		})
	}
}

// hashPassword returns password's Argon2id hash, failing the test on an
// error.
func hashPassword(t *testing.T, password string) passwordhash.Hash {
	t.Helper()
	hash, err := passwordhash.New(t.Context(), passwordhash.NewBudget(0), sensitive.NewText(password))
	require.NoError(t, err)
	return hash
}

// A context that ends before the hash reaches the caller as itself, not as a
// damaged stored hash.
func TestVerifyBackupCodeContext(t *testing.T) {
	stored := hashPassword(t, "ABCDEFGHJK")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := verifyBackupCode(ctx, passwordhash.NewBudget(0), "ABCDE-FGHJK", passwordhash.From(stored.Reveal()))

	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, errBackupHash)
}

func TestMatchBackupCode(t *testing.T) {
	stored := []passwordhash.Hash{hashPassword(t, "ZZZZZZZZZZ"), hashPassword(t, "ABCDEFGHJK")}

	matched, matchErr := matchBackupCode(t.Context(), passwordhash.NewBudget(0), "abcde-fghjk", stored)
	_, wrongErr := matchBackupCode(t.Context(), passwordhash.NewBudget(0), "ABCDE-FGHJM", stored)
	_, noneErr := matchBackupCode(t.Context(), passwordhash.NewBudget(0), "ABCDE-FGHJK", nil)
	damaged := passwordhash.From("damaged")
	_, damagedErr := matchBackupCode(t.Context(), passwordhash.NewBudget(0), "ABCDE-FGHJK", []passwordhash.Hash{damaged})
	_, laterErr := matchBackupCode(t.Context(), passwordhash.NewBudget(0), "ABCDE-FGHJM", []passwordhash.Hash{stored[0], damaged})

	require.NoError(t, matchErr)
	assert.Equal(t, 1, matched)
	require.ErrorIs(t, wrongErr, ErrInvalidCode)
	require.ErrorIs(t, noneErr, ErrInvalidCode)
	require.ErrorIs(t, damagedErr, errBackupHash)
	require.ErrorIs(t, damagedErr, errNotCompared)
	require.ErrorIs(t, laterErr, errBackupHash)
	assert.NotErrorIs(t, laterErr, errNotCompared, "the code failed to match the first hash")
}

// A context that ends before the first comparison checked nothing, so the
// attempt made no guess.
func TestMatchBackupCodeEnded(t *testing.T) {
	stored := []passwordhash.Hash{hashPassword(t, "ABCDEFGHJK")}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	attempt := &Attempt{verifier: &Verifier{budget: passwordhash.NewBudget(0)}}

	_, err := attempt.MatchBackupCode(ctx, sensitive.NewText("ABCDE-FGHJK"), stored)

	require.ErrorIs(t, err, errNotCompared)
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, attempt.mismatched)
}

// A code counts as a guess when a comparison found it wrong, even if the
// check then broke off, and never when it matched.
func TestMatchBackupCodeMismatch(t *testing.T) {
	stored := hashPassword(t, "ABCDEFGHJK")
	for name, c := range map[string]struct {
		// earlier is a code compared before on the same attempt, if any.
		earlier, code string
		stored        []passwordhash.Hash
		mismatched    bool
	}{
		"a match":                          {"", "ABCDE-FGHJK", []passwordhash.Hash{stored}, false},
		"a mismatch, then a match":         {"ABCDE-FGHJM", "ABCDE-FGHJK", []passwordhash.Hash{stored}, true},
		"a mismatch":                       {"", "ABCDE-FGHJM", []passwordhash.Hash{stored}, true},
		"a mismatch before a damaged hash": {"", "ABCDE-FGHJM", []passwordhash.Hash{stored, passwordhash.From("damaged")}, true},
		"a damaged hash first":             {"", "ABCDE-FGHJM", []passwordhash.Hash{passwordhash.From("damaged"), stored}, false},
		"no backup code left":              {"", "ABCDE-FGHJK", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			// Given an attempt that compared at most the earlier code
			attempt := &Attempt{verifier: &Verifier{budget: passwordhash.NewBudget(0)}}
			if c.earlier != "" {
				_, err := attempt.MatchBackupCode(t.Context(), sensitive.NewText(c.earlier), c.stored)
				require.ErrorIs(t, err, ErrInvalidCode)
			}

			// When the code is compared with the saved ones
			_, _ = attempt.MatchBackupCode(t.Context(), sensitive.NewText(c.code), c.stored)

			// Then only an attempt that found a code wrong is a guess
			assert.Equal(t, c.mismatched, attempt.mismatched)
		})
	}
}
