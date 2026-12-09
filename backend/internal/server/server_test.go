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

// [server.Run] closes the listener it was given when it fails before
// serving, in every role, so the port is free again.
func TestListenerClosedOnFailure(t *testing.T) {
	for _, role := range []config.Role{config.RoleAll, config.RoleAPI, config.RoleWorker} {
		t.Run(string(role), func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { listener.Close() })
			cfg := testConfig(t)
			cfg.Role = role

			err = server.Run(t.Context(), cfg, server.DefaultJobs(), microtime.Now, discard, listener)
			require.Error(t, err)

			_, err = net.Dial("tcp", listener.Addr().String())
			assert.Error(t, err, "the listener still accepts connections")
		})
	}
}
