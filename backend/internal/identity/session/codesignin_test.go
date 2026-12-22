package session

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/identity/totp"
)

// Only a code that was compared with something counts as a guess: a
// request that ended while it waited to compare gave nothing away.
func TestGuessed(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"a right code is a guess", nil, true},
		{"a wrong code is a guess", totp.ErrInvalidCode, true},
		// As totp.MatchBackupCode returns it.
		{"a request that ended before a comparison is none", fmt.Errorf("%w: %w", totp.ErrNotVerified, context.Canceled), false},
		{"any other failure is a guess", errors.New("damaged hash"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given how a check ended.
			ended := c.err

			// When it is asked whether that was a guess.
			got := guessed(ended)

			// Then only a check that compared nothing is none.
			assert.Equal(t, c.want, got)
		})
	}
}

// Six digits are an authenticator's code; anything else is tried as a
// backup code, also when it has six characters.
func TestIsTOTPCode(t *testing.T) {
	for _, c := range []struct {
		name, code string
		want       bool
	}{
		{"six digits are one", "012345", true},
		{"a letter among six characters makes it none", "01234a", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given what someone typed.
			typed := c.code

			// When it is asked which kind of code that is.
			got := isTOTPCode(typed)

			// Then only digits are an authenticator's.
			assert.Equal(t, c.want, got)
		})
	}
}
