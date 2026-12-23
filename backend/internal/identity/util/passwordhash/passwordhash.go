// Package passwordhash hashes secrets as Argon2id PHC strings.
package passwordhash

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/sync/semaphore"

	"amplop/internal/util/sensitive"
)

const (
	// OWASP's minimum Argon2id profile: 19 MiB, two passes, one lane.
	passwordMemory      = 19 * 1024 // KiB
	passwordIterations  = 2
	passwordParallelism = 1
	passwordSaltLength  = 16
	passwordKeyLength   = 32

	passwordParams = "m=%d,t=%d,p=%d"
	// Argon2 requires at least eight KiB per lane (RFC 9106).
	minMemoryPerLane = 8

	// memoryBudget is a budget's size unless a test sets another: six hashes
	// of [passwordMemory] at once.
	memoryBudget = 128 * 1024 // KiB

	// Bound verification work even when the stored parameters are damaged.
	// [Hash.Verify] holds their memory to the budget's size.
	maxPasswordIterations  = 10
	maxPasswordParallelism = 16
	maxPasswordHashLength  = 256
	// The reference implementation's shortest salt; RFC 9106 recommends 16
	// bytes but sets no minimum.
	minPasswordSaltLength = 8
	// RFC 9106's shortest tag.
	minPasswordKeyLength = 4
)

// Budget holds the memory, in KiB, of the Argon2id hashes in progress among
// those that share it. Each hash takes its own memory cost from it.
//
// DESIGN: Without a bound, requests from many clients at once each start a
// hash, since every throttle counts per client or per account, and enough
// of them exhaust memory. Hashes wait in arrival order; each waits until
// its memory is free or its context ends; a saved hash that needs more than
// the whole budget is refused. The budget bounds memory, not cores: hashes
// beyond the cores share them and finish later, while the total work per
// second stays the same. It counts what hashes ask for, not what the
// process holds: the garbage collector frees a finished hash's memory
// later, so under load the process briefly holds more.
type Budget struct {
	size   int64 // the KiB it holds in all
	memory *semaphore.Weighted
}

// NewBudget returns a [Budget] of kib KiB, all free. Zero or less is
// amplop's own size; only a test sets another. A new hash that needs more
// than the whole budget waits until its context ends.
func NewBudget(kib int64) *Budget {
	if kib <= 0 {
		kib = memoryBudget
	}
	return &Budget{size: kib, memory: semaphore.NewWeighted(kib)}
}

// ErrInvalidHash means the saved PHC string is malformed or exceeds work limits.
var ErrInvalidHash = errors.New("invalid password hash")

// Hash is a secret's Argon2id PHC string, which stores the work parameters
// and the salt with the hash. It prints, logs and encodes as a
// [sensitive.Text] does; its Reveal returns the string, e.g. for storage.
type Hash struct {
	// NOTE: embedded, so fmt, slog and encoders use the Text's methods; in
	// an unexported field they would skip them, and JSON would write {}.
	sensitive.Text
}

type decodedHash struct {
	memory      uint32
	iterations  uint32
	parallelism uint8
	salt        []byte
	key         []byte
}

// New returns password's Argon2id [Hash], with the work parameters and a
// fresh salt. It waits for its memory in budget and returns the context's
// error if ctx ends first. Callers own input validation and normalization;
// hashing preserves the input.
func New(ctx context.Context, budget *Budget, password sensitive.Text) (Hash, error) {
	salt := make([]byte, passwordSaltLength)
	rand.Read(salt)
	key, err := deriveKey(ctx, budget, password.Reveal(), decodedHash{
		memory: passwordMemory, iterations: passwordIterations, parallelism: passwordParallelism, salt: salt,
	}, passwordKeyLength)
	if err != nil {
		return Hash{}, err
	}

	params := fmt.Sprintf(passwordParams, passwordMemory, passwordIterations, passwordParallelism)
	return Hash{Text: sensitive.NewText(fmt.Sprintf("$argon2id$v=%d$%s$%s$%s", argon2.Version, params,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)))}, nil
}

// From returns the [Hash] whose PHC string is encoded, e.g. one read from
// storage. It does not check encoded; [Hash.Verify] does.
func From(encoded string) Hash {
	return Hash{Text: sensitive.NewText(encoded)}
}

// Verify reports whether password matches h, hashing with h's work
// parameters. It returns [ErrInvalidHash] for an unreadable h, or one that
// asks for more memory than the whole budget holds, without hashing. Like
// [New] it waits for its memory and returns the context's error if ctx ends
// first.
func (h Hash) Verify(ctx context.Context, budget *Budget, password sensitive.Text) (bool, error) {
	hash, err := decodePasswordHash(h.Reveal())
	if err != nil {
		return false, err
	}
	// Memory past the whole budget never frees, so a check that waited for it
	// would end only with ctx.
	if int64(hash.memory) > budget.size {
		return false, ErrInvalidHash
	}

	// The stored parameters, not the current ones, so changing the profile
	// keeps old passwords usable.
	key, err := deriveKey(ctx, budget, password.Reveal(), hash, uint32(len(hash.key)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(key, hash.key) == 1, nil
}

// deriveKey returns the Argon2id key of length for password with params'
// salt and costs once params' memory is free in the budget, or the
// context's error if ctx ends first.
func deriveKey(ctx context.Context, budget *Budget, password string, params decodedHash, length uint32) ([]byte, error) {
	// NOTE: an ended context gets no memory even when the budget has room.
	// Acquire's documentation leaves that case open; its source and its own
	// test refuse it (https://go.dev/issue/63615). TestBudgetEndedContext
	// fails if that changes.
	if err := budget.memory.Acquire(ctx, int64(params.memory)); err != nil {
		return nil, err
	}
	defer budget.memory.Release(int64(params.memory))

	return argon2.IDKey([]byte(password), params.salt, params.iterations, params.memory, params.parallelism, length), nil
}

func decodePasswordHash(encoded string) (decodedHash, error) {
	// NOTE: base64's Strict mode still skips CR and LF, so the decoding below
	// would accept a hash with a line break in its salt or key.
	if len(encoded) > maxPasswordHashLength || strings.ContainsAny(encoded, "\r\n") {
		return decodedHash{}, ErrInvalidHash
	}

	// The PHC string format, e.g. $argon2id$v=19$m=19456,t=2,p=1$salt$key.
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return decodedHash{}, ErrInvalidHash
	}

	var hash decodedHash
	_, err := fmt.Sscanf(parts[3], passwordParams, &hash.memory, &hash.iterations, &hash.parallelism)
	if err != nil || parts[3] != fmt.Sprintf(passwordParams, hash.memory, hash.iterations, hash.parallelism) {
		return decodedHash{}, ErrInvalidHash
	}
	// RFC 9106's lower bounds: one pass, one lane, eight KiB per lane.
	if hash.iterations == 0 || hash.parallelism == 0 || hash.memory < minMemoryPerLane*uint32(hash.parallelism) {
		return decodedHash{}, ErrInvalidHash
	}
	if hash.iterations > maxPasswordIterations || hash.parallelism > maxPasswordParallelism {
		return decodedHash{}, ErrInvalidHash
	}

	// The PHC format's Base64 has no padding; Strict refuses a second
	// spelling of the same bytes.
	encoding := base64.RawStdEncoding.Strict()
	hash.salt, err = encoding.DecodeString(parts[4])
	if err != nil || len(hash.salt) < minPasswordSaltLength {
		return decodedHash{}, ErrInvalidHash
	}
	hash.key, err = encoding.DecodeString(parts[5])
	if err != nil || len(hash.key) < minPasswordKeyLength {
		return decodedHash{}, ErrInvalidHash
	}

	return hash, nil
}
