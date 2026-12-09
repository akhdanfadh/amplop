package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"amplop/internal/infra/logging"
)

var errUsage = errors.New("usage: amplop serve | amplop worker | amplop migrate | amplop check-health | amplop export-openapi <path> | amplop recover-admin <email> | amplop rebuild-search")

func main() {
	// Count time in UTC, before anything reads the clock. DBOS names each
	// scheduled run after its time in the process's local zone, offset
	// included, so workers in different zones would name one hour's run
	// twice and run it twice. Every process counts in UTC; its log times
	// are UTC too. The image is UTC already.
	time.Local = time.UTC

	// One root logger for every service, so their lines carry request_id.
	logger := logging.New(os.Stderr)

	// SIGINT (Ctrl+C) and SIGTERM (docker stop) cancel ctx. The first
	// signal also restores default handling, so a second one exits at
	// once instead of waiting for shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	err := run(ctx, os.Args[1:], logger)
	stop()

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

	switch {
	case args[0] == "serve" && len(args) == 1:
		return serve(ctx, logger)
	case args[0] == "worker" && len(args) == 1:
		return worker(ctx, logger)
	case args[0] == "migrate" && len(args) == 1:
		return migrate(ctx, logger)
	case args[0] == "check-health" && len(args) == 1:
		return checkHealth(ctx, healthTimeout)
	case args[0] == "recover-admin" && len(args) == 2:
		return recoverAdmin(ctx, args[1])
	case args[0] == "export-openapi" && len(args) == 2:
		return exportOpenAPI(args[1], logger)
	case args[0] == "rebuild-search" && len(args) == 1:
		return rebuildSearch(ctx, os.Stdout)
	}
	return errUsage
}
