package s3

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/messagecontenttest"
)

// The store keeps what [messagecontent.Store] promises.
func TestContentContract(t *testing.T) {
	messagecontenttest.TestStore(t, func(t *testing.T) messagecontent.Store { return openStore(t) })
}

// put stores content under ref, failing the test on an error.
func put(t *testing.T, store messagecontent.Store, ref messagecontent.Ref, content string) {
	t.Helper()
	require.NoError(t, store.Put(t.Context(), ref, strings.NewReader(content)))
}
