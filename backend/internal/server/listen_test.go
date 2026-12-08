package server

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"amplop/internal/identity/identityapi"
	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/mailapi"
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
		done <- listen(ctx, listener, newAPI(discard, identityapi.Services{}, mailapi.Services{}, httpapi.Options{}).Handler(), discard)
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

// A stop while a client holds a connection it never sent a request on,
// as a browser's preconnect does, returns nil at once: the server closes
// the connection instead of waiting for it.
func TestListenShutdownUnusedConnection(t *testing.T) {
	// Given a server holding a connection that carried no request.
	listener := newListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- listen(ctx, listener, newAPI(discard, identityapi.Services{}, mailapi.Services{}, httpapi.Options{}).Handler(), discard)
	}()
	unused, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { unused.Close() })
	// The server takes connections in the order they arrive, so once a
	// request on a later connection is answered, it holds the unused one.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + listener.Addr().String() + "/api/v0/health")
	require.NoError(t, err)
	resp.Body.Close()

	// When its context is cancelled.
	cancel()

	// Then listen returns nil, without waiting for the connection.
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(shutdownTimeout + time.Second):
		require.FailNow(t, "listen did not return after cancel")
	}
}

// A stop lets a request already being served finish: closing the
// connections that carried no request spares it, and its client gets the
// answer.
func TestListenShutdownInFlightRequest(t *testing.T) {
	// Given a server holding a connection that carried no request, and
	// serving a request whose handler waits for the test.
	entered, release := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
	})
	listener := newListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- listen(ctx, listener, handler, discard) }()
	unused, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { unused.Close() })
	answered := make(chan error, 1)
	go func() {
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := client.Get("http://" + listener.Addr().String() + "/")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = fmt.Errorf("answered %d", resp.StatusCode)
			}
		}
		answered <- err
	}()
	// The server takes connections in the order they arrive, so once the
	// request is served, it holds the unused connection too.
	receive(t, entered, "the request did not reach the handler")

	// When its context is cancelled, and the request finishes once the
	// shutdown has closed the unused connection, which it does in the same
	// step it would cut any other.
	cancel()
	closed := make(chan struct{})
	go func() {
		_, _ = unused.Read(make([]byte, 1))
		close(closed)
	}()
	receive(t, closed, "the shutdown did not close the unused connection")
	close(release)

	// Then the client gets the answer, and listen returns nil.
	require.NoError(t, receive(t, answered, "the request got no answer"))
	require.NoError(t, receive(t, done, "listen did not return after cancel"))
}

// A connection the server accepts as its shutdown begins, too late for
// the shutdown to list it among those that carried no request, is closed
// as the server reports it, so the stop still returns nil at once.
func TestListenShutdownLateAccept(t *testing.T) {
	// Given a server holding one connection that carried no request, and
	// holding a second inside Accept.
	listener := &gatedListener{Listener: newListener(t), held: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() {
		select {
		case <-listener.release:
		default:
			close(listener.release)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- listen(ctx, listener, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), discard)
	}()
	first, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { first.Close() })
	late, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { late.Close() })
	receive(t, listener.held, "the server did not take the second connection")

	// When its context is cancelled, and the second connection reaches
	// the server once the shutdown has closed the first.
	cancel()
	firstClosed := make(chan struct{})
	go func() {
		_, _ = first.Read(make([]byte, 1))
		close(firstClosed)
	}()
	receive(t, firstClosed, "the shutdown did not close the unused connection")
	close(listener.release)

	// Then listen returns nil, without waiting for the late connection.
	require.NoError(t, receive(t, done, "listen did not return after cancel"))
}

// gatedListener stands in for the system's listener: it passes its first
// connection on at once, and holds the second until release closes,
// closing held once it has it.
type gatedListener struct {
	net.Listener
	accepted int
	held     chan struct{}
	release  chan struct{}
}

func (l *gatedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	// Serve calls Accept from one goroutine, so the count needs no lock.
	l.accepted++
	if l.accepted == 2 {
		close(l.held)
		<-l.release
	}
	return conn, nil
}

// receive returns the next value on ch, failing the test as a hang if none
// comes within shutdownTimeout and a second.
func receive[T any](t *testing.T, ch <-chan T, msg string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(shutdownTimeout + time.Second):
		require.FailNow(t, msg)
		var zero T
		return zero
	}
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
