package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"amplop/internal/httpapi"
)

var discard = slog.New(slog.DiscardHandler)

// Cancelling the context, as SIGINT or SIGTERM does, stops the server
// cleanly.
func TestListenShutdown(t *testing.T) {
	// Given a server started in the background and answering.
	listener := newListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- listen(ctx, listener, httpapi.New(discard, httpapi.Services{}).Handler(), discard)
	}()

	url := "http://" + listener.Addr().String() + "/api/v0/health"
	require.True(t, waitUp(url), "server did not start")

	// When its context is cancelled.
	cancel()

	// Then listen returns without error in time, and the port closes.
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(shutdownTimeout + time.Second):
		require.FailNow(t, "listen did not return after cancel")
	}

	_, err := http.Get(url) //nolint:bodyclose // The request must fail, so no body comes back.
	require.Error(t, err, "server still accepts requests after shutdown")
}

// newListener returns a listener on a loopback port of its own, closed
// when the test ends unless the code under test closed it first.
func newListener(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	return listener
}

func waitUp(url string) bool {
	for range 50 {
		response, err := http.Get(url)
		if err == nil {
			response.Body.Close()
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}
