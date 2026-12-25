package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"sync"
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

// listen serves handler on listener until ctx is cancelled, then lets
// in-flight requests finish and closes the connections that carried no
// request. It closes listener. It returns the error that stopped serving,
// or the shutdown's error, such as the context's when requests outlast the
// timeout.
func listen(ctx context.Context, listener net.Listener, handler http.Handler, logger *slog.Logger) error {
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

	// NOTE: close the connections that never carried a request once
	// shutdown begins. Shutdown counts such a connection busy until it is 5
	// seconds old (net/http), as long as shutdownTimeout, so a client that
	// opened one and sent nothing, e.g. a browser's preconnect, would make
	// the stop fail. Go drops a request that arrives on one after shutdown
	// began anyway. This relies on behaviour net/http does not document:
	// Shutdown runs the hook after it marks the server shutting down, and
	// Serve reports a connection's StateNew after accepting it, so one
	// accepted as the hook runs is closed as it is reported. listen
	// serves HTTP/1.
	var mu sync.Mutex
	unused := map[net.Conn]struct{}{}
	shuttingDown := false
	server.ConnState = func(conn net.Conn, state http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case state == http.StateNew && shuttingDown:
			conn.Close() //nolint:errcheck // The connection is dropped either way; its close error says nothing more.
		case state == http.StateNew:
			unused[conn] = struct{}{}
		default:
			delete(unused, conn)
		}
	}
	server.RegisterOnShutdown(func() {
		mu.Lock()
		defer mu.Unlock()
		shuttingDown = true
		for conn := range unused {
			conn.Close() //nolint:errcheck // The connection is dropped either way; its close error says nothing more.
		}
	})

	// 1. Serve until ctx is cancelled or serving fails.
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(namelessListener{listener}) }()
	logger.InfoContext(ctx, "starting HTTP server", "addr", listener.Addr().String())

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	// 2. Stop taking requests and let in-flight ones finish.
	logger.InfoContext(ctx, "shutting down HTTP server")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	return server.Shutdown(shutdownCtx)
}
