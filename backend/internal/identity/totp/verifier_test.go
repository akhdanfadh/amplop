package totp

import (
	"bytes"
	"context"
	"encoding/base64"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// RFC 6238's SHA-1 secret, encoded as base32.
const vectorSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// clockVerifier returns a verifier that has only a clock, all [Verifier.verify]
// needs.
func clockVerifier(clock *fakeClock) *Verifier { return &Verifier{now: clock.Now} }

func TestVerifyVectors(t *testing.T) {
	// RFC 6238 Appendix B: the last six digits of each SHA-1 result.
	cases := []struct {
		at   int64
		code string
		step int64
	}{
		{59, "287082", 1},
		{1111111109, "081804", 37037036},
		{1111111111, "050471", 37037037},
		{1234567890, "005924", 41152263},
		{2000000000, "279037", 66666666},
		{20000000000, "353130", 666666666},
	}
	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			clock := &fakeClock{now: time.Unix(c.at, 0)}
			verifier := clockVerifier(clock)

			step, err := verifier.verify(vectorSecret, c.code, -1)

			require.NoError(t, err)
			assert.Equal(t, c.step, step)
		})
	}
}

func TestVerifyWindow(t *testing.T) {
	// RFC 4226 counters 1 through 5. At Unix second 90 the current step is 3.
	cases := []struct {
		name, code string
		step       int64
		valid      bool
	}{
		{"previous", "359152", 2, true},
		{"current", "969429", 3, true},
		{"next", "338314", 4, true},
		{"too old", "287082", 0, false},
		{"too new", "254676", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clock := &fakeClock{now: time.Unix(90, 0)}
			step, err := clockVerifier(clock).verify(vectorSecret, c.code, -1)
			if !c.valid {
				require.ErrorIs(t, err, ErrInvalidCode)
				assert.Zero(t, step)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.step, step)
		})
	}
}

func TestVerifyReplay(t *testing.T) {
	clock := &fakeClock{now: time.Unix(90, 0)}
	verifier := clockVerifier(clock)
	accepted, err := verifier.verify(vectorSecret, "969429", -1)
	require.NoError(t, err)

	// A repeated or older step cannot pass after storage records acceptance.
	for _, code := range []string{"969429", "359152"} {
		_, err := verifier.verify(vectorSecret, code, accepted)
		require.ErrorIs(t, err, ErrInvalidCode)
	}
	newer, err := verifier.verify(vectorSecret, "338314", accepted)
	require.NoError(t, err)
	assert.Equal(t, int64(4), newer)

	// Accepting a clock-ahead code consumes it even when server time catches up.
	clock.Advance(30 * time.Second)
	_, err = verifier.verify(vectorSecret, "338314", newer)
	require.ErrorIs(t, err, ErrInvalidCode)
}

func TestVerifyBoundary(t *testing.T) {
	clock := &fakeClock{now: time.Unix(90, 0).Add(-time.Nanosecond)}
	verifier := clockVerifier(clock)
	_, err := verifier.verify(vectorSecret, "338314", -1)
	require.ErrorIs(t, err, ErrInvalidCode)

	clock.Advance(time.Nanosecond)
	step, err := verifier.verify(vectorSecret, "338314", -1)
	require.NoError(t, err)
	assert.Equal(t, int64(4), step)
}

func TestVerifyInvalidCode(t *testing.T) {
	for _, code := range []string{"", "12345", "1234567", " 969429", "969429 ", "96942x", "96942\n", "\u0669\u0666\u0669\u0664\u0662\u0669"} {
		t.Run(code, func(t *testing.T) {
			clock := &fakeClock{now: time.Unix(90, 0)}
			step, err := clockVerifier(clock).verify(vectorSecret, code, -1)
			require.ErrorIs(t, err, ErrInvalidCode)
			assert.Zero(t, step)
		})
	}
}

func TestVerifyInvalidSecret(t *testing.T) {
	for _, secret := range []string{"", "private-invalid-secret", "!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!"} {
		t.Run(secret, func(t *testing.T) {
			clock := &fakeClock{now: time.Unix(90, 0)}
			step, err := clockVerifier(clock).verify(secret, "969429", -1)
			require.ErrorIs(t, err, errSecret)
			assert.Zero(t, step)
			if secret != "" {
				assert.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func TestVerifyEpoch(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	verifier := clockVerifier(clock)
	step, err := verifier.verify(vectorSecret, "755224", -1)
	require.NoError(t, err)
	assert.Zero(t, step)

	clock.Advance(-time.Nanosecond)
	_, err = verifier.verify(vectorSecret, "755224", -1)
	require.ErrorIs(t, err, errClock)
}

func TestIsAuthenticatorCode(t *testing.T) {
	for name, c := range map[string]struct {
		code string
		want bool
	}{
		"six digits":        {"012345", true},
		"five digits":       {"01234", false},
		"seven digits":      {"0123456", false},
		"a letter":          {"01234a", false},
		"a non-ASCII digit": {"0123\u0665", false}, // An Arabic digit of two bytes, so the text has six.
	} {
		t.Run(name, func(t *testing.T) {
			// When the code's form is read
			got := IsAuthenticatorCode(sensitive.NewText(c.code))

			// Then only an authenticator's form passes
			assert.Equal(t, c.want, got)
		})
	}
}

// An attempt counts toward a limit until it is exactly the limit's window
// old, and a refusal lasts until the oldest attempt that counts leaves it.
func TestCodeLimits(t *testing.T) {
	now := time.Date(2026, time.October, 29, 12, 0, 0, 0, time.UTC)
	// attempts returns n attempts, all of them age old.
	attempts := func(n int, age time.Duration) []time.Time {
		return slices.Repeat([]time.Time{now.Add(-age)}, n)
	}
	// older returns nineteen attempts that fill no short window, and one
	// that is age old.
	older := func(age time.Duration) []time.Time {
		return append(attempts(19, time.Hour), now.Add(-age))
	}
	for name, c := range map[string]struct {
		earlier []time.Time
		want    time.Duration
	}{
		"four in the short window leave room":      {attempts(4, 0), 0},
		"five just made wait the short window":     {attempts(5, 0), 15 * time.Minute},
		"five wait for the oldest to leave":        {append(attempts(4, 0), now.Add(-10*time.Minute)), 5 * time.Minute},
		"five a moment before the cutoff wait":     {attempts(5, 15*time.Minute-time.Nanosecond), time.Nanosecond},
		"five at the cutoff no longer count":       {attempts(5, 15*time.Minute), 0},
		"nineteen in the long window leave room":   {attempts(19, time.Hour), 0},
		"twenty wait for the oldest to leave":      {older(20 * time.Hour), 4 * time.Hour},
		"twenty a moment before the cutoff wait":   {older(24*time.Hour - time.Nanosecond), time.Nanosecond},
		"twenty with one at the cutoff leave room": {older(24 * time.Hour), 0},
	} {
		t.Run(name, func(t *testing.T) {
			// When one more attempt is asked for
			wait := attemptlimit.Wait(c.earlier, now, shortLimit, longLimit)

			// Then it waits until both limits have room
			assert.Equal(t, c.want, wait)
		})
	}
}

// An authenticator's code counts as a guess only when it was found wrong: a
// saved secret that is none, or a clock before 1970, is the server's fault.
// Once an attempt found a code wrong, nothing makes it free again.
func TestAttemptVerifyMismatch(t *testing.T) {
	keys, err := encryption.New("1:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	require.NoError(t, err)
	member := memberid.From(42)
	at := time.Unix(90, 0)
	for name, c := range map[string]struct {
		// earlier is a code compared before on the same attempt, if any.
		secret, earlier, code string
		at                    time.Time
		mismatched            bool
		want                  error
	}{
		"a match":                             {vectorSecret, "", "969429", at, false, nil},
		"a wrong code":                        {vectorSecret, "", "000000", at, true, ErrInvalidCode},
		"a wrong code, then a match":          {vectorSecret, "000000", "969429", at, true, nil},
		"a secret that is no authenticator's": {"private-invalid-secret", "", "969429", at, false, errSecret},
		"a clock before 1970":                 {vectorSecret, "", "969429", time.Unix(-1, 0), false, errClock},
	} {
		t.Run(name, func(t *testing.T) {
			// Given an attempt that compared at most the earlier code
			attempt := &Attempt{verifier: &Verifier{keys: keys, now: func() time.Time { return c.at }}, userID: member}
			factor := Factor{Secret: keys.Seal(sensitive.NewText(c.secret), secretOwner(member)), LastStep: -1}
			if c.earlier != "" {
				_, err := attempt.Verify(factor, sensitive.NewText(c.earlier))
				require.ErrorIs(t, err, ErrInvalidCode)
			}

			// When the code is compared with the saved secret
			_, err := attempt.Verify(factor, sensitive.NewText(c.code))

			// Then only an attempt that found a code wrong is a guess
			require.ErrorIs(t, err, c.want)
			assert.Equal(t, c.mismatched, attempt.mismatched)
		})
	}
}

// An attempt is given back with a context that outlives its request, so one
// whose client has gone is still given back, but ends after
// [releaseTimeout], so a stuck database holds no request open.
func TestReleaseContext(t *testing.T) {
	// The clock of a synctest bubble is fake, so nothing waits.
	synctest.Test(t, func(t *testing.T) {
		// Given a request that has already ended.
		type key struct{}
		request, end := context.WithCancel(context.WithValue(t.Context(), key{}, "the request's value"))
		end()

		// When its attempt is to be given back.
		release, cancel := releaseContext(request)
		defer cancel()

		// Then the context is open, with the request's values, until the
		// bound.
		require.NoError(t, release.Err())
		assert.Equal(t, "the request's value", release.Value(key{}))
		time.Sleep(releaseTimeout - time.Nanosecond)
		synctest.Wait()
		require.NoError(t, release.Err())
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assert.ErrorIs(t, release.Err(), context.DeadlineExceeded)
	})
}
