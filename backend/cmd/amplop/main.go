package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"amplop/internal/infra/logging"
)

// errUsage reports arguments no command takes; main prints [usage] for it.
var errUsage = errors.New("wrong arguments")

// command is one amplop command: its name, the names of its arguments as
// the usage text prints them, e.g. "path" for <path>, and its code, which
// receives those arguments.
type command struct {
	name string
	args []string
	run  func(ctx context.Context, args []string, logger *slog.Logger) error
}

// commands lists every command, in the order the usage text prints them.
//
// A command's name says what it does, verb first: one verb when that is
// enough, e.g. start, or a verb then its object, as lower-case words
// joined by single hyphens, e.g. recover-admin. What a command acts on
// follows it as an argument, e.g. recover-admin <email>. An option is two
// dashes and hyphenated words, and changes how a command does its work,
// never which work it does: other work is a command of its own.
// [TestCommandNames] holds each name's form; review holds the rest.
//
// DESIGN: Commands are not grouped under a shared first word, the way a
// search command holding a rebuild command would be. With about ten, a
// flat list is short, and groups would give two ways to name one command.
var commands = []command{
	{name: "start", run: func(ctx context.Context, _ []string, logger *slog.Logger) error {
		return start(ctx, logger)
	}},
	{name: "migrate", run: func(ctx context.Context, _ []string, logger *slog.Logger) error {
		return migrate(ctx, logger)
	}},
	{name: "record-restore", run: func(ctx context.Context, _ []string, _ *slog.Logger) error {
		return recordRestore(ctx, os.Stdout)
	}},
	{name: "check-health", run: func(ctx context.Context, _ []string, _ *slog.Logger) error {
		return checkCopy(ctx, healthPath, healthTimeout)
	}},
	{name: "check-ready", run: func(ctx context.Context, _ []string, _ *slog.Logger) error {
		return checkCopy(ctx, readyPath, healthTimeout)
	}},
	{name: "export-openapi", args: []string{"path"}, run: func(_ context.Context, args []string, logger *slog.Logger) error {
		return exportOpenAPI(args[0], logger)
	}},
	{name: "recover-admin", args: []string{"email"}, run: func(ctx context.Context, args []string, _ *slog.Logger) error {
		return recoverAdmin(ctx, args[0])
	}},
	{name: "clear-limits", run: func(ctx context.Context, _ []string, _ *slog.Logger) error {
		return clearLimits(ctx, os.Stdout)
	}},
	{name: "rebuild-search", run: func(ctx context.Context, _ []string, _ *slog.Logger) error {
		return rebuildSearch(ctx, os.Stdout)
	}},
}

func main() {
	// Count time in UTC, before anything reads the clock. DBOS names each
	// scheduled run after its time in the process's local zone, offset
	// included, so workers in different zones could name one hour's run
	// twice, and run it twice when one takes over from another. Every
	// process counts in UTC; its log times are UTC too. The image is UTC
	// already.
	time.Local = time.UTC

	// One root logger for every service, so their lines carry request_id.
	logger := logging.New(os.Stderr)
	logging.WithholdStandard(logger)

	// SIGINT (Ctrl+C) and SIGTERM (docker stop) cancel ctx. The first
	// signal also restores default handling, so a second one exits at
	// once instead of waiting for shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	err := run(ctx, os.Args[1:], logger)
	stop()

	// Plain text, not a log line: a log value would print the usage
	// text's line breaks as \n.
	if errors.Is(err, errUsage) {
		fmt.Fprint(os.Stderr, usage())
		os.Exit(1)
	}
	if err != nil {
		logger.ErrorContext(ctx, "amplop failed", "err", err)
		os.Exit(1)
	}
}

// run executes one command. Example: amplop export-openapi openapi.json
func run(ctx context.Context, args []string, logger *slog.Logger) error {
	if len(args) == 0 {
		return errUsage
	}

	for _, c := range commands {
		if args[0] == c.name && len(args)-1 == len(c.args) {
			return c.run(ctx, args[1:], logger)
		}
	}
	return errUsage
}

// usage returns the usage text: every command with its arguments, one per
// line, e.g. "  amplop export-openapi <path>".
func usage() string {
	var text strings.Builder
	text.WriteString("usage:\n")
	for _, c := range commands {
		fmt.Fprintf(&text, "  amplop %s", c.name)
		for _, arg := range c.args {
			fmt.Fprintf(&text, " <%s>", arg)
		}
		text.WriteString("\n")
	}
	return text.String()
}
