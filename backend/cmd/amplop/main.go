package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"amplop/internal/config"
	"amplop/internal/dbos"
	"amplop/internal/httpapi"
	"amplop/internal/logging"
	"amplop/internal/repository/postgres"
	"amplop/internal/server"
)

const exportPerm = 0o644 // new files: owner writes, everyone reads

var errUsage = errors.New("usage: amplop serve | amplop worker | amplop migrate | amplop health | amplop export <path> | amplop recover-admin <email> | amplop search rebuild")

func main() {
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

// run executes one command. Example: amplop export openapi.json
func run(ctx context.Context, args []string, logger *slog.Logger) error {
	if len(args) == 0 {
		return errUsage
	}

	switch {
	case args[0] == "serve" && len(args) == 1:
		cfg, listener, err := listenOn(func(cfg config.Config) string { return cfg.HTTPAddr })
		if err != nil {
			return err
		}
		return server.Serve(ctx, cfg, time.Now, logger, listener)
	case args[0] == "worker" && len(args) == 1:
		cfg, listener, err := listenOn(func(cfg config.Config) string { return cfg.WorkerHTTPAddr })
		if err != nil {
			return err
		}
		return server.RunWorker(ctx, cfg, dbos.DefaultJobs(), time.Now, logger, listener)
	case args[0] == "migrate" && len(args) == 1:
		return migrate(ctx, logger)
	case args[0] == "health" && len(args) == 1:
		return health(ctx, healthTimeout)
	case args[0] == "recover-admin" && len(args) == 2:
		return recoverAdmin(ctx, args[1])
	case args[0] == "export" && len(args) == 2:
		return export(args[1], logger)
	case args[0] == "search" && len(args) == 2 && args[1] == "rebuild":
		return searchRebuild(ctx, os.Stdout)
	}
	return errUsage
}

// listenOn reads the settings, then listens on the address addr picks from
// them, so a missing setting or a busy port fails before anything starts.
// It returns the settings and the listener, or the first error.
func listenOn(addr func(config.Config) string) (config.Config, net.Listener, error) {
	cfg, err := config.Load()
	if err != nil {
		return config.Config{}, nil, err
	}
	listener, err := net.Listen("tcp", addr(cfg))
	if err != nil {
		return config.Config{}, nil, err
	}
	return cfg, listener, nil
}

// migrate applies pending database migrations, then exits. serve never
// migrates: a deploy runs migrate once before starting servers.
func migrate(ctx context.Context, logger *slog.Logger) error {
	url, err := config.DatabaseURL()
	if err != nil {
		return err
	}
	return postgres.Migrate(ctx, url, logger)
}

// export writes the OpenAPI document to path without starting a listener.
func export(path string, logger *slog.Logger) error {
	doc, err := httpapi.New(logger, httpapi.Services{}).OpenAPI()
	if err != nil {
		return err
	}
	return os.WriteFile(path, doc, exportPerm)
}
