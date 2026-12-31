package main

import (
	"context"
	"errors"
	"os"

	"golang.org/x/term"

	"amplop/internal/infra/config"
	"amplop/internal/server"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// recoverAdmin runs amplop recover-admin for email, as options asks, with the
// database settings alone, on the process's terminal or piped input.
func recoverAdmin(ctx context.Context, email string, options server.RecoveryOptions) error {
	// The database settings are the only ones read.
	database, err := config.Database()
	if err != nil {
		return err
	}

	// Read from the terminal without echo, or one line from a pipe.
	var readPassword func() (sensitive.Text, error)
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		state, err := term.GetState(fd)
		if err != nil {
			return errors.New("cannot read terminal settings")
		}
		// Restore echo even if a signal cancels a blocked password read.
		defer term.Restore(fd, state) //nolint:errcheck // A failure leaves only echo off, which `stty sane` turns back on.
		readPassword = func() (sensitive.Text, error) {
			password, err := term.ReadPassword(fd)
			return sensitive.NewText(string(password)), err
		}
	}

	return server.RecoverAdmin(ctx, database, email, options, os.Stdin, os.Stdout, readPassword, microtime.Now)
}
