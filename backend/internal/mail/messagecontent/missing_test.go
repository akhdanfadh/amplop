package messagecontent_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/folder"
	"amplop/internal/util/microtime"
)

// A copy stopped while it looks for content reports the stop, and does not
// log it as a folder that can't be listed.
func TestContentMissingStopped(t *testing.T) {
	// Given a content folder, and a start that is stopped.
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	store, err := folder.Open(t.Context(), t.TempDir(), microtime.Now, logger)
	require.NoError(t, err)
	service := messagecontent.New(nil, nil, nil, store, nil, microtime.Now, logger)
	ctx, stop := context.WithCancel(t.Context())
	stop()

	// When the start looks for missing content.
	missing, err := service.ContentMissing(ctx)

	// Then it returns the stop, and logs nothing.
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, missing)
	assert.Empty(t, logs.String())
}
