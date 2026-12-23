package passwordhash

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/sensitive"
)

// hashPassword returns password's hash, failing the test on an error.
func hashPassword(t *testing.T, password string) Hash {
	t.Helper()
	encoded, err := New(t.Context(), NewBudget(0), sensitive.NewText(password))
	require.NoError(t, err)
	return encoded
}

// takeBudget returns a budget with kib of its memory taken.
func takeBudget(t *testing.T, kib int64) *Budget {
	t.Helper()
	budget := NewBudget(0)
	require.True(t, budget.memory.TryAcquire(kib))
	return budget
}

func TestNew(t *testing.T) {
	t.Parallel()
	const password = "a long password with spaces"

	encoded := hashPassword(t, password)
	match, err := encoded.Verify(t.Context(), NewBudget(0), sensitive.NewText(password))

	require.NoError(t, err)
	assert.True(t, match)
	assert.Regexp(t, `^\$argon2id\$v=19\$m=19456,t=2,p=1\$[A-Za-z0-9+/]{22}\$[A-Za-z0-9+/]{43}$`, encoded.Reveal())
}

// A hash prints and logs as a Text's placeholder, alone or inside a value,
// and JSON refuses it.
func TestHashHidden(t *testing.T) {
	t.Parallel()
	hash := hashPassword(t, "a long password with spaces")
	placeholder := fmt.Sprint(sensitive.NewText("any text"))
	type row struct{ Owner Hash }

	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		assert.Equal(t, placeholder, fmt.Sprintf(format, hash), format)
	}
	assert.Equal(t, "{Owner:"+placeholder+"}", fmt.Sprintf("%+v", row{hash}))
	assert.Equal(t, placeholder, slog.AnyValue(hash).Resolve().String())
	_, err := json.Marshal(row{hash})
	require.Error(t, err)
}

func TestNewSalt(t *testing.T) {
	t.Parallel()
	const password = "a long password with spaces"

	first := hashPassword(t, password)
	second := hashPassword(t, password)

	firstParts := strings.Split(first.Reveal(), "$")
	secondParts := strings.Split(second.Reveal(), "$")
	require.Len(t, firstParts, 6)
	require.Len(t, secondParts, 6)
	assert.NotEqual(t, firstParts[4], secondParts[4])
	match, err := second.Verify(t.Context(), NewBudget(0), sensitive.NewText(password))
	require.NoError(t, err)
	assert.True(t, match)
}

func TestVerify(t *testing.T) {
	t.Parallel()
	const password = " a long password \u00e9\U0001f512\x00 "
	encoded := hashPassword(t, password)
	cases := []struct {
		name     string
		password string
		match    bool
	}{
		{"same", password, true},
		{"wrong", "a different password", false},
		{"empty", "", false},
		{"trimmed", strings.TrimSpace(password), false},
		{"changed suffix", password + "x", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			match, err := encoded.Verify(t.Context(), NewBudget(0), sensitive.NewText(c.password))

			require.NoError(t, err)
			assert.Equal(t, c.match, match)
		})
	}
}

// These reference-CLI vectors come from x/crypto/argon2's TestVectors.
// They also check that verification uses stored costs and lengths.
func TestVerifyVectors(t *testing.T) {
	t.Parallel()
	encoded := []string{
		"$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ$ZVrRXqxlLcWfcXCnMyv0m4Rpvh/bnCi7",
		"$argon2id$v=19$m=256,t=3,p=2$c29tZXNhbHQ$RmjTCsQYfmh47t6s8P2DxaCjDbLMFu8L",
	}

	for _, hash := range encoded {
		match, err := From(hash).Verify(t.Context(), NewBudget(0), sensitive.NewText("password"))

		require.NoError(t, err)
		assert.True(t, match)
	}
}

func TestVerifyMalformed(t *testing.T) {
	t.Parallel()
	const encoded = "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ$ZVrRXqxlLcWfcXCnMyv0m4Rpvh/bnCi7"
	cases := []struct {
		name string
		hash string
	}{
		{"empty", ""},
		{"not PHC", "not a password hash"},
		{"missing prefix", strings.TrimPrefix(encoded, "$")},
		{"extra field", encoded + "$extra"},
		{"other algorithm", strings.Replace(encoded, "argon2id", "argon2i", 1)},
		{"old version", strings.Replace(encoded, "v=19", "v=16", 1)},
		{"future version", strings.Replace(encoded, "v=19", "v=20", 1)},
		{"missing parameter", strings.Replace(encoded, ",p=1", "", 1)},
		{"parameter suffix", strings.Replace(encoded, "p=1", "p=1junk", 1)},
		{"negative memory", strings.Replace(encoded, "m=64", "m=-1", 1)},
		{"memory overflow", strings.Replace(encoded, "m=64", "m=4294967296", 1)},
		{"zero memory", strings.Replace(encoded, "m=64", "m=0", 1)},
		{"memory below lane limit", strings.Replace(encoded, "m=64", "m=7", 1)},
		{"memory below two lanes", strings.ReplaceAll(strings.Replace(encoded, "m=64", "m=8", 1), "p=1", "p=2")},
		{"memory over cap", strings.Replace(encoded, "m=64", "m=131073", 1)},
		{"zero iterations", strings.Replace(encoded, "t=1", "t=0", 1)},
		{"iterations over cap", strings.Replace(encoded, "t=1", "t=11", 1)},
		{"zero parallelism", strings.Replace(encoded, "p=1", "p=0", 1)},
		{"parallelism overflow", strings.Replace(encoded, "p=1", "p=256", 1)},
		{"parallelism over cap", strings.ReplaceAll(strings.Replace(encoded, "m=64", "m=256", 1), "p=1", "p=17")},
		{"empty salt", strings.Replace(encoded, "c29tZXNhbHQ", "", 1)},
		{"short salt", strings.Replace(encoded, "c29tZXNhbHQ", "MTIzNDU2Nw", 1)},
		{"invalid salt", strings.Replace(encoded, "c29tZXNhbHQ", "*", 1)},
		{"padded salt", strings.Replace(encoded, "c29tZXNhbHQ", "c29tZXNhbHQ=", 1)},
		{"noncanonical salt", strings.Replace(encoded, "c29tZXNhbHQ", "c29tZXNhbHR", 1)},
		{"newline in salt", strings.Replace(encoded, "c29tZXNhbHQ", "c29t\nZXNhbHQ", 1)},
		{"empty key", encoded[:strings.LastIndex(encoded, "$")+1]},
		{"short key", encoded[:strings.LastIndex(encoded, "$")+1] + "YWJj"},
		{"invalid key", encoded + "*"},
		{"newline in key", encoded + "\n"},
		{"oversized", strings.Replace(encoded, "c29tZXNhbHQ", strings.Repeat("YWFh", 64), 1)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A check that waited for memory no budget holds would never end.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			match, err := From(c.hash).Verify(ctx, NewBudget(0), sensitive.NewText("password"))

			require.ErrorIs(t, err, ErrInvalidHash)
			require.EqualError(t, err, "invalid password hash")
			assert.False(t, match)
		})
	}
}

// Without room for its memory, a hash or a check waits, and gives up when
// its context ends.
func TestBudgetFull(t *testing.T) {
	t.Parallel()
	encoded := hashPassword(t, "a long password with spaces")
	budget := takeBudget(t, memoryBudget-passwordMemory+1)
	hashCtx, cancelHash := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancelHash()
	verifyCtx, cancelVerify := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancelVerify()

	_, hashErr := New(hashCtx, budget, sensitive.NewText("a long password with spaces"))
	match, verifyErr := encoded.Verify(verifyCtx, budget, sensitive.NewText("a long password with spaces"))

	require.ErrorIs(t, hashErr, context.DeadlineExceeded)
	require.ErrorIs(t, verifyErr, context.DeadlineExceeded)
	assert.False(t, match)
}

// A hash runs when the budget has room for exactly its memory.
func TestBudgetFits(t *testing.T) {
	t.Parallel()
	budget := takeBudget(t, memoryBudget-passwordMemory)

	_, err := New(t.Context(), budget, sensitive.NewText("a long password with spaces"))

	require.NoError(t, err)
}

// A context that already ended gets no memory, even when the budget has
// room.
func TestBudgetEndedContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := New(ctx, NewBudget(0), sensitive.NewText("a long password with spaces"))

	require.ErrorIs(t, err, context.Canceled)
}

// A waiting hash runs once its memory frees.
//
// DESIGN: the test runs in a [synctest] bubble, so [synctest.Wait] returns
// once the hash is done or waiting, with no timer to guess how long a hash
// takes. A hash with free memory is done before Wait returns, so a hash
// that ignored the budget would fail the first check.
func TestBudgetFreed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Given a full budget and a hash waiting for it.
		budget := takeBudget(t, memoryBudget)
		done := make(chan error, 1)
		go func() {
			_, err := New(t.Context(), budget, sensitive.NewText("a long password with spaces"))
			done <- err
		}()
		// Wait needs the semaphore to wait on a channel and hold no mutex;
		// a hang after an x/sync upgrade means that changed.
		synctest.Wait()
		select {
		case err := <-done:
			require.Fail(t, "hash ran without its memory", "error: %v", err)
		default:
		}

		// When the budget frees.
		budget.memory.Release(memoryBudget)

		// Then the hash finishes.
		synctest.Wait()
		select {
		case err := <-done:
			require.NoError(t, err)
		default:
			require.Fail(t, "hash still waiting after its memory freed")
		}
	})
}

// An unreadable hash is refused without waiting for memory.
func TestBudgetMalformed(t *testing.T) {
	t.Parallel()
	budget := takeBudget(t, memoryBudget)

	_, err := From("not a password hash").Verify(t.Context(), budget, sensitive.NewText("password"))

	require.ErrorIs(t, err, ErrInvalidHash)
}

// A saved hash may ask for as much memory as the whole budget holds: one
// KiB more is refused (TestVerifyMalformed's "memory over cap").
func TestBudgetLargestHash(t *testing.T) {
	t.Parallel()
	encoded := fmt.Sprintf("$argon2id$v=19$m=%d,t=1,p=1$c29tZXNhbHQ$YWJjZA", memoryBudget)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	match, err := From(encoded).Verify(ctx, NewBudget(0), sensitive.NewText("password"))

	require.NoError(t, err)
	assert.False(t, match)
}
