// Package identitycli runs identity's command-line flows, e.g. amplop
// recover-admin, on a console the command hands it.
//
// DESIGN: the console is standard types, so cmd/amplop and the server
// tests run the same flow through package server, and the one identity type
// they name is the recovery's options, which identity and server pass on under
// names of their own; identity's prompts, text, and errors stay in the area.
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
	"amplop/internal/identity/systememail"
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

// RecoverAdmin runs amplop recover-admin for the administrator with email, as
// options asks, through command, on console, until it ends or ctx ends. It
// returns the recovery's safe error, or one saying success is unconfirmed when
// ctx ends first.
func RecoverAdmin(ctx context.Context, command *recovery.Command, email string, options recovery.Options, console Console) error {
	return interruptible(ctx, func() error {
		return runRecovery(ctx, email, options, command, console)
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
func runRecovery(ctx context.Context, email string, options recovery.Options, command *recovery.Command, console Console) error {
	// Find the administrator before asking for anything.
	user, err := command.Administrator(ctx, email)
	if err != nil {
		return recoveryError(err)
	}

	// Name the mail server: an operator whose warning email never came would
	// otherwise not learn that someone else's is in place. A failed read costs
	// only that sentence, since a recovery needs no mail settings.
	mailServer, _ := command.MailServer(ctx)

	// On a terminal this also asks to continue.
	password, err := console.recoveryInput(ctx, user.Email, options, mailServer)
	if err != nil {
		return err
	}

	removed, err := command.Recover(ctx, email, password, options)
	if err != nil {
		return recoveryError(err)
	}
	if options.RemoveSystemEmail {
		return writeSummary(console.Output, removedLine(removed))
	}

	blocker, err := command.NoticeBlocker(ctx)
	lines := []string{noticeLine(blocker, err)}
	// Without a terminal nothing has named the mail server yet.
	if console.ReadPassword == nil && mailServer != nil {
		lines = append(lines, mailServerLine(*mailServer, "run this command again with --remove-system-email"))
	}
	return writeSummary(console.Output, lines...)
}

// recoveryInput reads the new password and, on a terminal, the operator's
// confirmation to recover the administrator with email, as options asks. The
// question names mailServer, the one amplop sends through, unless it is nil. It
// returns an error when either read fails, the operator declines, or ctx ends
// during the reads.
func (c Console) recoveryInput(ctx context.Context, email string, options recovery.Options, mailServer *systememail.Server) (sensitive.Text, error) {
	password, err := c.password()
	if err != nil {
		return sensitive.Text{}, err
	}
	if c.ReadPassword != nil {
		_, err := fmt.Fprintf(c.Output, "Recover administrator %q. This replaces the password, removes TOTP and backup codes, ends all sessions, sign-in challenges and password reset links, and clears failed attempts.%s\nContinue? [y/N] ",
			email, systemEmailEffect(options, mailServer))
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

// systemEmailEffect returns what the question adds about system email: that
// options removes the settings, or else what to do when mailServer is not the
// operator's. It names mailServer unless it is nil, and is empty when there is
// nothing to add.
func systemEmailEffect(options recovery.Options, mailServer *systememail.Server) string {
	if options.RemoveSystemEmail {
		sendThrough := ""
		if mailServer != nil {
			sendThrough = ", which send through " + mailServerName(*mailServer)
		}
		return " It also removes the system email settings" + sendThrough + ", so amplop sends no email until you save them again."
	}
	if mailServer != nil {
		return "\n" + mailServerLine(*mailServer, "answer n and run this command with --remove-system-email")
	}
	return ""
}

// mailServerLine returns the line that names server as the one amplop sends
// through, and says to do remedy if it is not the operator's.
func mailServerLine(server systememail.Server, remedy string) string {
	yours := "your mail server"
	if server.Username != "" {
		yours += " and your account there"
	}
	return fmt.Sprintf("amplop sends its emails, password reset links among them, through %s. If this is not %s, %s.", mailServerName(server), yours, remedy)
}

// mailServerName returns server's host, and its username if it has one. Whoever
// saved them chose them, so they are quoted, which escapes a character that
// would reorder or hide text on a terminal.
func mailServerName(server systememail.Server) string {
	if server.Username == "" {
		return fmt.Sprintf("%q", server.Host)
	}
	return fmt.Sprintf("%q as %q", server.Host, server.Username)
}

// removedLine returns the line about removed, the settings a recovery with the
// option removed: that they are gone and what they were, all but the password,
// since nothing else records them. The values are quoted as in
// [mailServerName]. When removed is nil it says that none were saved. Either way
// nobody is emailed about the recovery.
func removedLine(removed *recovery.RemovedSystemEmail) string {
	if removed == nil {
		return "No system email settings are saved, so amplop sends no email, also none about this recovery, until you save them in Settings, System email."
	}

	username := "no username"
	if removed.Username != "" {
		username = fmt.Sprintf("username %q", removed.Username)
	}
	return fmt.Sprintf("The system email settings are removed, so amplop sends no email, also none about this recovery, until you save them again in Settings, System email. They were: host %q, port %d, security %s, %s, From address %q, From name %q.",
		removed.Host, removed.Port, removed.Security, username, removed.FromAddress, removed.FromName)
}

// writeSummary writes to output what a recovery changed, then lines, what
// becomes of amplop's emails. It returns an error when output fails.
func writeSummary(output io.Writer, lines ...string) error {
	if _, err := fmt.Fprint(output,
		"Password replaced. Two-factor authentication and its backup codes are removed. Every session, unfinished sign-in and password reset link is ended.\n"+
			"Sign in with the new password. Two-factor authentication is off until you set it up again.\n"+
			strings.Join(lines, "\n")+"\n"); err != nil {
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
	for _, known := range []error{emailaddress.ErrInvalid, account.ErrUserNotFound, recovery.ErrForbidden, account.ErrPasswordInvalid, recovery.ErrCurrentPassword} {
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
