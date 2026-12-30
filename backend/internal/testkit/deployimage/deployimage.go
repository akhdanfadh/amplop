// Package deployimage reads the images docker/compose.yaml runs, so tests
// start the PostgreSQL and Meilisearch that a deployment does, the
// environment it gives a service, and whether it starts one under Docker's
// init process, for a test that needs those too.
//
// DESIGN: All come from docker/compose.yaml rather than from a copy written
// in Go, which would drift when the Compose file changes. The callers name
// its services, and so do the files of measure/, scripts/check-versions.sh,
// scripts/check-upgrade.sh, scripts/check-release-file.sh,
// scripts/smoke-test.sh, scripts/check-measure.sh, scripts/amplop-image.sh,
// scripts/check-release-files.sh, and scripts/release-note.sh: whoever
// renames one changes those that name it.
package deployimage

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"go.yaml.in/yaml/v3"
)

// Ref returns the image reference docker/compose.yaml gives the service
// serviceName, e.g. Ref("postgres"). It returns an error if the file cannot
// be read or parsed, or names no image for the service.
func Ref(serviceName string) (string, error) {
	service, err := read(composeFile(), serviceName)
	if err != nil {
		return "", err
	}
	if service.Image == "" {
		return "", fmt.Errorf("docker/compose.yaml names no image for %q", serviceName)
	}
	return service.Image, nil
}

// Environment returns the environment variables docker/compose.yaml gives
// the service serviceName, as written there: a value that names a setting,
// e.g. ${AMPLOP_MEILISEARCH_KEY:?...}, is not filled in. It returns an error
// if the file cannot be read or parsed, or gives the service no environment.
func Environment(serviceName string) (map[string]string, error) {
	service, err := read(composeFile(), serviceName)
	if err != nil {
		return nil, err
	}
	if len(service.Environment) == 0 {
		return nil, fmt.Errorf("docker/compose.yaml gives %q no environment", serviceName)
	}
	return service.Environment, nil
}

// Init reports whether docker/compose.yaml starts the service serviceName
// under Docker's init process, false also for a service the file does not
// have. It returns an error if the file cannot be read or parsed.
func Init(serviceName string) (bool, error) {
	service, err := read(composeFile(), serviceName)
	return service.Init, err
}

// composeService is what the tests read of a service in a Compose file.
type composeService struct {
	Image       string            `yaml:"image"`
	Environment map[string]string `yaml:"environment"`
	Init        bool              `yaml:"init"`
}

// read returns the service serviceName of the Compose file at path, empty if
// the file has none. It returns an error if the file cannot be read or
// parsed.
func read(path, serviceName string) (composeService, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return composeService{}, err
	}
	var compose struct {
		Services map[string]composeService `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		return composeService{}, fmt.Errorf("read %s: %w", path, err)
	}
	return compose.Services[serviceName], nil
}

// composeFile returns docker/compose.yaml's path.
func composeFile() string {
	// From this source file's path, not the working directory, which is each
	// calling package's own. go test -trimpath would leave no such path.
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "docker", "compose.yaml")
}
