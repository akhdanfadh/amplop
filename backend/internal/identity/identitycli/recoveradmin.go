// Package identitycli runs identity's command-line flows, e.g. amplop
// recover-admin, on a console the command hands it.
//
// DESIGN: the console is standard types, so cmd/amplop and the server
// tests run the same flow through package server, and neither names an
// identity type; identity's prompts, text and errors stay in the area.
package identitycli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"amplop/internal/identity/account"
	"amplop/internal/identity/recovery"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/sensitive"
)

// Console is where a command reads and writes: Input and Output, and
// ReadPassword, set only on a terminal, which reads one password without
// echo.
type Console struct {
	Input        io.Reader
	Output       io.Writer
	ReadPassword func() (sensitive.Text, error)
}

// RecoverAdmin runs amplop recover-admin for the administrator with email
// through command, on console, until it ends or ctx ends. It returns the
// recovery's safe error, or one saying success is unconfirmed when ctx
// ends first.
func RecoverAdmin(ctx context.Context, command *recovery.Command, email string, console Console) error {
	return interruptible(ctx, func() error {
		return runRecovery(ctx, email, command, console)
	})
}

// interruptible runs run and returns its error, or one saying success is
// unconfirmed when ctx ends first.
func interruptible(ctx context.Context, run func() error) error {
	// A blocked console read cannot be cancelled, so the flow runs apart
	// and an interrupt answers at once.
	done := make(chan error, 1)
	go func() {
		done <- run()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return errors.New("recovery interrupted; success is unconfirmed")
	}
}

// runRecovery keeps input and output at the command boundary, outside
// recovery's rules.
func runRecovery(ctx context.Context, email string, command *recovery.Command, console Console) error {
	// 1. Find the administrator before asking for anything.
	user, err := command.Administrator(ctx, email)
	if err != nil {
		return recoveryError(err)
	}

	// 2. Read the new password, and on a terminal ask to continue.
	password, err := console.recoveryInput(ctx, user.Email)
	if err != nil {
		return err
	}

	// 3. Recover, saving the notice in the same transaction.
	if err := command.Recover(ctx, email, password); err != nil {
		return recoveryError(err)
	}

	// 4. Report what changed, then whether the administrators will be emailed.
	blocker, err := command.NoticeBlocker(ctx)
	return writeSummary(console.Output, blocker, err)
}

// recoveryInput reads the new password and, on a terminal, the operator's
// confirmation to recover the administrator with email. It returns an
// error when either read fails, the operator declines, or ctx ends during
// the reads.
func (c Console) recoveryInput(ctx context.Context, email string) (sensitive.Text, error) {
	password, err := c.password()
	if err != nil {
		return sensitive.Text{}, err
	}
	if c.ReadPassword != nil {
		_, err := fmt.Fprintf(c.Output, "Recover administrator %q. This replaces the password, removes TOTP and backup codes, ends all sessions, sign-in challenges and password reset links, and clears failed attempts.\nContinue? [y/N] ", email)
		if err != nil {
			return sensitive.Text{}, errors.New("could not write recovery confirmation")
		}
		answer, err := recoveryLine(c.Input)
		if err != nil {
			return sensitive.Text{}, err
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
		default:
			return sensitive.Text{}, errors.New("recovery cancelled; nothing changed")
		}
	}

	// An interrupt during the reads stops the recovery before it is sent.
	if err := ctx.Err(); err != nil {
		return sensitive.Text{}, errors.New("recovery interrupted before submission")
	}
	return password, nil
}

// writeSummary writes to output what a recovery changed, then whether the
// administrators will be emailed given the notice's blocker and the error
// from reading it. It returns an error when output fails.
func writeSummary(output io.Writer, blocker recovery.NoticeOutcome, err error) error {
	if _, err := fmt.Fprint(output,
		"Password replaced. Two-factor authentication and its backup codes are removed. Every session, unfinished sign-in and password reset link is ended.\n"+
			"Sign in, then set up TOTP, which amplop asks for at once, to restore administrator access.\n"+
			noticeLine(blocker, err)+"\n"); err != nil {
		return errors.New("recovery completed, but could not write the summary")
	}
	return nil
}

// noticeLine returns the line telling the operator whether the worker will
// email the administrators about the recovery, and if not, why.
func noticeLine(blocker recovery.NoticeOutcome, err error) string {
	switch {
	case err != nil:
		// The recovery stands; only this check failed, and its cause can
		// hold connection details.
		return "Could not check whether the administrators will be emailed."
	case blocker == recovery.NoticeNotConfigured:
		return "System email is not configured; the administrators will be emailed only if it is set up and tested before the worker tries."
	case blocker == recovery.NoticeNotTested:
		return "System email has not passed a test message; the administrators will be emailed only if one passes before the worker tries."
	}
	return "Every active administrator will be emailed about this recovery once the worker runs."
}

// Unknown storage errors may contain credentials; only known safe errors reach logs.
func recoveryError(err error) error {
	for _, known := range []error{emailaddress.ErrInvalid, account.ErrUserNotFound, recovery.ErrForbidden, account.ErrPasswordInvalid} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errors.New("administrator recovery failed; success is unconfirmed")
}

func (c Console) password() (sensitive.Text, error) {
	if c.ReadPassword == nil {
		line, err := recoveryLine(c.Input)
		if err != nil {
			return sensitive.Text{}, err
		}
		return sensitive.NewText(line), nil
	}
	first, err := c.secret("New password: ")
	if err != nil {
		return sensitive.Text{}, err
	}
	second, err := c.secret("Repeat password: ")
	if err != nil {
		return sensitive.Text{}, err
	}
	if first.Reveal() != second.Reveal() {
		return sensitive.Text{}, errors.New("passwords do not match; nothing changed")
	}
	return first, nil
}

func (c Console) secret(prompt string) (sensitive.Text, error) {
	if _, err := fmt.Fprint(c.Output, prompt); err != nil {
		return sensitive.Text{}, errors.New("could not write password prompt")
	}
	password, err := c.ReadPassword()
	_, writeErr := fmt.Fprintln(c.Output)
	if err != nil {
		return sensitive.Text{}, errors.New("could not read password")
	}
	if writeErr != nil {
		return sensitive.Text{}, errors.New("could not write password prompt")
	}
	return password, nil
}

func recoveryLine(input io.Reader) (string, error) {
	// Four bytes per code point plus CRLF bounds input without trimming passwords.
	const limit = account.PasswordMaxLength*utf8.UTFMax + 2
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, limit), limit)
	// Scan can return buffered text despite a read error; reject that text.
	if !scanner.Scan() || scanner.Err() != nil {
		return "", fmt.Errorf("could not read recovery input; supply one line of at most %d characters", account.PasswordMaxLength)
	}
	return scanner.Text(), nil
}
