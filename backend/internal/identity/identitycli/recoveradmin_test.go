package identitycli

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"amplop/internal/identity/account"
	"amplop/internal/util/sensitive"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Piped input is one line, read as it is, never echoed or confirmed.
func TestRecoverAdminInputPiped(t *testing.T) {
	var output bytes.Buffer
	console := Console{Input: strings.NewReader("  a recovery password  \nignored line\n"), Output: &output}

	password, err := console.recoveryInput(t.Context(), "admin@example.com")

	require.NoError(t, err)
	assert.Equal(t, "  a recovery password  ", password.Reveal())
	assert.Empty(t, output.String())
}

// A terminal reads the password twice without echo, then recovers only on
// yes to a question naming the administrator.
func TestRecoverAdminInputTerminal(t *testing.T) {
	for _, c := range []struct {
		name, repeat, confirmation string
		confirmed                  bool
	}{
		{"yes", "a recovery password", "y\n", true},
		{"yes word", "a recovery password", "YES\n", true},
		{"default no", "a recovery password", "\n", false},
		{"explicit no", "a recovery password", "n\n", false},
		{"missing confirmation", "a recovery password", "", false},
		{"mismatch", "another password", "y\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var output bytes.Buffer
			passwords := []string{"a recovery password", c.repeat}
			console := Console{Input: strings.NewReader(c.confirmation), Output: &output, ReadPassword: func() (sensitive.Text, error) {
				password := passwords[0]
				passwords = passwords[1:]
				return sensitive.NewText(password), nil
			}}

			password, err := console.recoveryInput(t.Context(), "admin@example.com")

			if c.confirmed {
				require.NoError(t, err)
				assert.Equal(t, "a recovery password", password.Reveal())
			} else {
				require.Error(t, err)
				assert.True(t, password.IsZero())
			}
			assert.Contains(t, output.String(), "New password: \nRepeat password: \n")
			assert.NotContains(t, output.String(), "a recovery password")
			assert.NotContains(t, output.String(), "another password")
			if c.repeat == "a recovery password" {
				assert.Contains(t, output.String(), `Recover administrator "admin@example.com".`)
				assert.Contains(t, output.String(), "Continue? [y/N]")
			}
		})
	}
}

// Piped input is cut at its line ending and bounded in length.
func TestRecoverAdminInputLine(t *testing.T) {
	for _, ending := range []string{"", "\n", "\r\n"} {
		console := Console{Input: strings.NewReader(" a recovery password " + ending), Output: &bytes.Buffer{}}

		password, err := console.recoveryInput(t.Context(), "admin@example.com")

		require.NoError(t, err)
		assert.Equal(t, " a recovery password ", password.Reveal())
	}

	for name, input := range map[string]string{"empty": "", "too long": strings.Repeat("a", account.PasswordMaxLength*utf8.UTFMax+3)} {
		console := Console{Input: strings.NewReader(input), Output: &bytes.Buffer{}}

		_, err := console.recoveryInput(t.Context(), "admin@example.com")

		assert.EqualError(t, err, "could not read recovery input; supply one line of at most 128 characters", name)
	}
}

type recoveryReadError struct {
	input string
}

func (r recoveryReadError) Read(p []byte) (int, error) {
	return copy(p, r.input), errors.New("private-read-error")
}

// A failed read, even one that returned part of a line, ends the recovery
// with fixed text that quotes neither the input nor the cause.
func TestRecoverAdminInputReadErrors(t *testing.T) {
	const password = "private password prefix"
	readFails := func() (sensitive.Text, error) { return sensitive.Text{}, errors.New("private-read-error") }
	readsPassword := func() (sensitive.Text, error) { return sensitive.NewText(password), nil }
	for _, c := range []struct {
		name, input  string
		readPassword func() (sensitive.Text, error)
	}{
		{name: "piped"},
		{name: "terminal", readPassword: readFails},
		{name: "part of the password", input: password},
		{name: "part of the confirmation", input: "y", readPassword: readsPassword},
	} {
		t.Run(c.name, func(t *testing.T) {
			var output, logs bytes.Buffer
			console := Console{Input: recoveryReadError{input: c.input}, Output: &output, ReadPassword: c.readPassword}

			got, err := console.recoveryInput(t.Context(), "admin@example.com")

			require.Error(t, err)
			assert.True(t, got.IsZero())
			slog.New(slog.NewTextHandler(&logs, nil)).ErrorContext(t.Context(), "amplop failed", "err", err)
			for _, text := range []string{err.Error(), output.String(), logs.String()} {
				assert.NotContains(t, text, password)
				assert.NotContains(t, text, "private-read-error")
			}
		})
	}
}

// A context ended during the reads stops the recovery before it is sent.
func TestRecoverAdminInputCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	console := Console{Input: strings.NewReader("y\n"), Output: &bytes.Buffer{}, ReadPassword: func() (sensitive.Text, error) {
		cancel()
		return sensitive.NewText("a recovery password"), nil
	}}

	password, err := console.recoveryInput(ctx, "admin@example.com")

	require.EqualError(t, err, "recovery interrupted before submission")
	assert.True(t, password.IsZero())
}

// A summary that cannot be written says the recovery completed.
func TestRecoverAdminSummary(t *testing.T) {
	err := writeSummary(&failingWrite{at: 1}, "", nil)

	require.EqualError(t, err, "recovery completed, but could not write the summary")
}

// A prompt, its line end, or the confirmation that cannot be written ends
// the recovery before anything changes, and a prompt that did not show
// reads no password.
func TestRecoverAdminInputWriteErrors(t *testing.T) {
	for _, c := range []struct {
		name string
		// at is the write that fails: the two password prompts each write the
		// prompt, then its line end, before the confirmation.
		at   int
		want string
	}{
		{"password prompt", 1, "could not write password prompt"},
		{"line end after the password", 2, "could not write password prompt"},
		{"confirmation", 5, "could not write recovery confirmation"},
	} {
		t.Run(c.name, func(t *testing.T) {
			reads := 0
			console := Console{Input: strings.NewReader("y\n"), Output: &failingWrite{at: c.at}, ReadPassword: func() (sensitive.Text, error) {
				reads++
				return sensitive.NewText("a recovery password"), nil
			}}

			password, err := console.recoveryInput(t.Context(), "admin@example.com")

			require.EqualError(t, err, c.want)
			assert.True(t, password.IsZero())
			if c.at == 1 {
				assert.Zero(t, reads, "the password was read after a prompt that did not show")
			}
		})
	}
}

// failingWrite fails its write number at, counting from 1, and accepts
// every other.
type failingWrite struct{ at, writes int }

func (f *failingWrite) Write(p []byte) (int, error) {
	f.writes++
	if f.writes == f.at {
		return 0, errors.New("private-write-error")
	}
	return len(p), nil
}
