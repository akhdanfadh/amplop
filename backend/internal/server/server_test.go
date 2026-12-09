package server_test

import (
	"log/slog"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/config"
	"amplop/internal/server"
	"amplop/internal/util/microtime"
)

var discard = slog.New(slog.DiscardHandler)

// testConfig returns valid settings whose database, search index, and
// object store are on port 1, where nothing answers.
func testConfig(t *testing.T) config.Config {
	t.Helper()
	env := map[string]string{
		"AMPLOP_DATABASE_URL":         "postgres://u:p@127.0.0.1:1/amplop",
		"AMPLOP_PUBLIC_URL":           "https://mail.example.com",
		"AMPLOP_ENCRYPTION_KEYS":      "1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
		"AMPLOP_MEILISEARCH_URL":      "http://127.0.0.1:1",
		"AMPLOP_MEILISEARCH_KEY":      "a-test-master-key",
		"AMPLOP_S3_ENDPOINT":          "http://127.0.0.1:1",
		"AMPLOP_S3_ACCESS_KEY_ID":     "test-key-id",
		"AMPLOP_S3_SECRET_ACCESS_KEY": "test-secret-access-key",
	}
	cfg, err := config.Parse(func(name string) string { return env[name] })
	require.NoError(t, err)
	return cfg
}

// [server.Serve] and [server.RunWorker] close the listener they were given
// when they fail before serving, so the port is free again.
func TestListenerClosedOnFailure(t *testing.T) {
	run := map[string]func(net.Listener) error{
		"serve": func(listener net.Listener) error {
			return server.Serve(t.Context(), testConfig(t), microtime.Now, discard, listener)
		},
		"worker": func(listener net.Listener) error {
			return server.RunWorker(t.Context(), testConfig(t), server.DefaultJobs(), microtime.Now, discard, listener)
		},
	}
	for name, start := range run {
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { listener.Close() })

			err = start(listener)
			require.Error(t, err)

			_, err = net.Dial("tcp", listener.Addr().String())
			assert.Error(t, err, "the listener still accepts connections")
		})
	}
}
