package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Server limits.
const (
	// ReadHeaderTimeout stops clients that send headers slowly to hold
	// connections open (Slowloris).
	readHeaderTimeout = 5 * time.Second
	// readTimeout and [writeTimeout] cap a whole request body and response:
	// a slow upload or a streaming response (e.g. server-sent events)
	// must extend its own deadline with [http.ResponseController].
	readTimeout  = 30 * time.Second
	writeTimeout = 30 * time.Second
	idleTimeout  = 120 * time.Second

	// shutdownTimeout bounds how long in-flight requests may finish.
	// It stays below Docker's default 10s grace period before SIGKILL.
	shutdownTimeout = 5 * time.Second
)

// listen serves handler on addr until ctx is cancelled, then lets in-flight
// requests finish. It returns the error that stopped serving, or the
// shutdown's error, such as the context's when requests outlast the timeout.
func listen(ctx context.Context, addr string, handler http.Handler, logger *slog.Logger) error {
	// ErrorLog routes net/http's internal errors, e.g. a failed TLS
	// handshake, into the same log.
	server := http.Server{
		Handler:           handler,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	// 1. Bind before logging, so a busy port never logs a false start.
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	// 2. Serve until ctx is cancelled or serving fails.
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	logger.InfoContext(ctx, "starting HTTP server", "addr", listener.Addr().String())

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	// 3. Stop taking requests and let in-flight ones finish.
	logger.InfoContext(ctx, "shutting down HTTP server")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	return server.Shutdown(shutdownCtx)
}
