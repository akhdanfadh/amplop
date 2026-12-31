package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"amplop/internal/infra/logging"
	"amplop/internal/server"
)

// errUsage reports arguments no command takes; main prints [usage] for it.
var errUsage = errors.New("wrong arguments")

// version is the release the program was built as, e.g. "v0.2.0", which
// scripts/build-image.sh sets. Empty: any other build, e.g. make image's.
var version string

// logVersion logs the version, or "unreleased" for a build without one.
//
// DESIGN: start and migrate call it before anything can fail, so the lines
// someone copies after a failed one hold the version the image was built with.
func logVersion(ctx context.Context, logger *slog.Logger) {
	logger.InfoContext(ctx, "starting amplop", "version", cmp.Or(version, "unreleased"))
}

// runFunc is a command's code. It receives the arguments, without the options.
type runFunc func(ctx context.Context, args []string, logger *slog.Logger) error

// command is one amplop command: its name, the names of its arguments as
// the usage text prints them, e.g. "path" for <path>, and its code. A command
// that takes options has withOptions instead of run: it defines them on flags
// and returns the code, which reads them once they are parsed.
type command struct {
	name        string
	args        []string
	run         runFunc
	withOptions func(flags *flag.FlagSet) runFunc
}

// parser returns the options c takes, to parse a command line with, and c's
// code.
func (c command) parser() (*flag.FlagSet, runFunc) {
	flags := flag.NewFlagSet(c.name, flag.ContinueOnError)
	flags.SetOutput(io.Discard) // The usage text says it all.
	if c.withOptions != nil {
		return flags, c.withOptions(flags)
	}
	return flags, c.run
}

// commands lists every command, in the order the usage text prints them.
//
// A command's name says what it does, verb first: one verb when that is
// enough, e.g. start, or a verb then its object, as lower-case words
// joined by single hyphens, e.g. recover-admin. What a command acts on
// follows it as an argument, e.g. recover-admin <email>. An option is two
// dashes and hyphenated words, and changes how a command does its work,
// never which work it does: other work is a command of its own, unless both
// must commit together, as recover-admin --remove-system-email does.
// Package flag parses the options, which stand before the arguments. It also
// takes one dash, e.g. -remove-system-email, a value, e.g.
// --remove-system-email=false, and an option given twice, whose last value
// counts. An argument that starts with a dash goes after "--".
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
	{name: "start-maintenance", run: func(ctx context.Context, _ []string, _ *slog.Logger) error {
		return startMaintenance(ctx, os.Stdout)
	}},
	{name: "end-maintenance", run: func(ctx context.Context, _ []string, _ *slog.Logger) error {
		return endMaintenance(ctx, os.Stdout)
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
	{name: "recover-admin", args: []string{"email"}, withOptions: func(flags *flag.FlagSet) runFunc {
		var options server.RecoveryOptions
		flags.BoolVar(&options.RemoveSystemEmail, "remove-system-email", false, "")
		return func(ctx context.Context, args []string, _ *slog.Logger) error {
			return recoverAdmin(ctx, args[0], options)
		}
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
		if args[0] != c.name {
			continue
		}

		// Refuse an option the command does not take, or one in the wrong place:
		// ignoring it would do other work than the operator asked for. Parsing
		// stops at the first argument, so an option after it counts as an
		// argument too many.
		flags, code := c.parser()
		if flags.Parse(args[1:]) == nil && flags.NArg() == len(c.args) {
			return code(ctx, flags.Args(), logger)
		}
	}
	return errUsage
}

// usage returns the usage text: every command with its options and its
// arguments, one per line, e.g. "  amplop export-openapi <path>".
func usage() string {
	var text strings.Builder
	text.WriteString("usage:\n")
	for _, c := range commands {
		fmt.Fprintf(&text, "  amplop %s", c.name)
		flags, _ := c.parser()
		flags.VisitAll(func(option *flag.Flag) { fmt.Fprintf(&text, " [--%s]", option.Name) })
		for _, arg := range c.args {
			fmt.Fprintf(&text, " <%s>", arg)
		}
		text.WriteString("\n")
	}
	return text.String()
}
