// Package apitests holds the server's tests at the HTTP API: each starts
// amplop with servertest, on a database of its own, and talks to it as a
// client does. Each test calls t.Parallel itself.
package apitests

import (
	"testing"

	"amplop/internal/server/servertest"
)

func TestMain(m *testing.M) {
	servertest.Main(m)
}
