// Package deployimage reads the images deploy/compose.yaml runs, so tests
// start the PostgreSQL, Meilisearch, and SeaweedFS that a deployment does.
// Only tests import it.
//
// DESIGN: The tests take their images from deploy/compose.yaml rather than
// from a copy written in Go, which would drift when the Compose file's
// images are updated.
package deployimage

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"go.yaml.in/yaml/v3"
)

// Ref returns the image reference deploy/compose.yaml gives the service
// named service, e.g. Ref("postgres"). It returns an error if the file
// cannot be read or parsed, or names no image for service.
func Ref(service string) (string, error) {
	data, err := os.ReadFile(composeFile())
	if err != nil {
		return "", err
	}

	var compose struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		return "", fmt.Errorf("read deploy/compose.yaml: %w", err)
	}

	image := compose.Services[service].Image
	if image == "" {
		return "", fmt.Errorf("deploy/compose.yaml names no image for %q", service)
	}
	return image, nil
}

// composeFile returns deploy/compose.yaml's path.
func composeFile() string {
	// From this source file's path, not the working directory, which is each
	// calling package's own. go test -trimpath would leave no such path.
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "deploy", "compose.yaml")
}
