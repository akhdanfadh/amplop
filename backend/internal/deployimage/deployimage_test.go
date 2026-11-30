package deployimage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each image a test starts is pinned by version and digest.
func TestRef(t *testing.T) {
	for _, service := range []string{"postgres", "meilisearch", "seaweedfs"} {
		t.Run(service, func(t *testing.T) {
			image, err := Ref(service)

			require.NoError(t, err)
			assert.Regexp(t, `^[a-z/]+:[^@]+@sha256:[0-9a-f]{64}$`, image)
		})
	}
}

// A service with no image is an error, not an empty reference.
func TestRefUnknown(t *testing.T) {
	_, err := Ref("amplop-unknown")

	require.ErrorContains(t, err, `"amplop-unknown"`)
}
