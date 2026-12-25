package deployimage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each image a test starts is pinned by version and digest.
func TestRef(t *testing.T) {
	for _, service := range []string{"postgres", "meilisearch"} {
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

// Meilisearch's environment is read as the file has it, so a value that
// names a setting is not filled in.
func TestEnvironment(t *testing.T) {
	// When
	environment, err := Environment("meilisearch")

	// Then
	require.NoError(t, err)
	assert.Contains(t, environment["MEILI_MASTER_KEY"], "${AMPLOP_MEILISEARCH_KEY:")
}

// A service with no environment is an error, not an empty one, which would
// start a container without the deployment's settings.
func TestEnvironmentUnknown(t *testing.T) {
	// When
	_, err := Environment("amplop-unknown")

	// Then
	require.ErrorContains(t, err, `"amplop-unknown"`)
}

// A Compose file that cannot be read or parsed is an error that names the
// file, not a file without the service.
func TestReadBroken(t *testing.T) {
	// Given
	folder := t.TempDir()
	notYAML := filepath.Join(folder, "not-yaml.yaml")
	require.NoError(t, os.WriteFile(notYAML, []byte("services: ["), 0o600))

	for name, path := range map[string]string{
		"a missing file is refused":         filepath.Join(folder, "missing.yaml"),
		"a file that is no YAML is refused": notYAML,
	} {
		t.Run(name, func(t *testing.T) {
			// When
			_, err := read(path, "meilisearch")

			// Then
			require.ErrorContains(t, err, path)
		})
	}
}
