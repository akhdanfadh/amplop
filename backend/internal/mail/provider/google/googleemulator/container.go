package googleemulator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/moby/moby/api/types/build"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client/pkg/jsonmessage"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	// controlPort is where the image's control server listens.
	controlPort = "4000/tcp"
	// startTimeout is how long the container may take to answer.
	startTimeout = 60 * time.Second
	// logLimit is how much of a failed container's output, or of the
	// control server's refusal, an error keeps.
	logLimit = 4096
)

// loopback is the address the container's port is published on.
var loopback = netip.MustParseAddr("127.0.0.1")

// emulatorContainer is the program's container: a control server that
// starts and stops emulators in it and passes each request on to the
// emulator it names.
type emulatorContainer struct {
	url    *url.URL // the control server's address on this machine
	client *http.Client
}

// programContainer returns the program's container, which the first call
// starts, or the error that start failed with; later calls return the
// same result.
var programContainer = sync.OnceValues(startContainer)

// startContainer builds the image and starts a container of it running
// the control server, google-emulator/control.mjs, on a port Docker
// chooses. It returns an error, with the container's output if there is
// any, when the container does not become ready.
//
// DESIGN: no test owns the container, so none stops it: Testcontainers'
// reaper removes it when the go test command that ran the program ends,
// as the reaper's session is that command's, so under go test ./... it
// outlives its program. A package's tests then need no TestMain for it,
// and a run limited with -run starts it only if a test it runs needs
// Google.
func startContainer() (*emulatorContainer, error) {
	image, err := buildImage()
	if err != nil {
		return nil, fmt.Errorf("build the image: %w", err)
	}

	ctx := context.Background()
	c, err := testcontainers.Run(ctx, image,
		testcontainers.WithEntrypoint("node", "control.mjs"),
		testcontainers.WithExposedPorts(controlPort),
		testcontainers.WithHostConfigModifier(func(hc *container.HostConfig) {
			// An empty host port lets Docker choose one, on loopback only.
			hc.PortBindings = network.PortMap{
				network.MustParsePort(controlPort): {{HostIP: loopback}},
			}
		}),
		testcontainers.WithConfigModifier(func(config *container.Config) {
			// The image's check asks the emulator the development stack runs,
			// which the control server is not: it would fail every two
			// seconds, each time starting another Node process.
			config.Healthcheck = &container.HealthConfig{Test: []string{"NONE"}}
		}),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/health").
			WithPort(controlPort).
			WithStartupTimeout(startTimeout)),
	)
	if err != nil {
		err = fmt.Errorf("%w%s", err, containerOutput(ctx, c))
		if c != nil {
			if stop := testcontainers.TerminateContainer(c); stop != nil {
				err = fmt.Errorf("%w; stop it: %w", err, stop)
			}
		}
		return nil, err
	}
	port, err := c.MappedPort(ctx, controlPort)
	if err != nil {
		if stop := testcontainers.TerminateContainer(c); stop != nil {
			err = fmt.Errorf("%w; stop it: %w", err, stop)
		}
		return nil, err
	}
	return &emulatorContainer{
		url:    &url.URL{Scheme: "http", Host: net.JoinHostPort(loopback.String(), port.Port())},
		client: &http.Client{Timeout: requestTimeout},
	}, nil
}

// startEmulator starts an emulator with seed that names base as its own
// address, and returns its ID. It returns an error with the control
// server's reason if it refuses, e.g. a seed emulate rejects.
func (c *emulatorContainer) startEmulator(seed Seed, base *url.URL) (string, error) {
	body, err := json.Marshal(map[string]any{"seed": seedConfig(seed), "baseUrl": base.String()})
	if err != nil {
		return "", fmt.Errorf("emulator seed: %w", err)
	}
	resp, err := c.client.Post(c.url.JoinPath("/instances").String(), "application/json", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	if resp.StatusCode != http.StatusCreated {
		return "", refusal(resp)
	}
	var started struct{ ID string }
	if err := json.NewDecoder(resp.Body).Decode(&started); err != nil {
		return "", fmt.Errorf("read the started emulator: %w", err)
	}
	return started.ID, nil
}

// stopEmulator stops the emulator with id.
func (c *emulatorContainer) stopEmulator(id string) error {
	req, err := http.NewRequest(http.MethodDelete, c.url.JoinPath("/instances", id).String(), nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	if resp.StatusCode != http.StatusNoContent {
		return refusal(resp)
	}
	return nil
}

// refusal returns the control server's answer resp as an error.
func refusal(resp *http.Response) error {
	text, _ := io.ReadAll(io.LimitReader(resp.Body, logLimit))
	return fmt.Errorf("the emulator's control server answered %s: %s", resp.Status, text)
}

// buildImage builds the image from google-emulator/ and returns its ID, or
// the build's error. Only the first call in a test program builds; later
// calls return the same result.
//
// DESIGN: building, rather than taking an existing image as found, keeps
// tests on the checkout's emulator: a stale image would run another
// emulate version or patch. Docker answers from its cache unless
// google-emulator/ changed; the first build needs network access for the
// npm registry. Skipping the tests when no image is there, the
// alternative, would let make check pass with no Gmail test run.
//
// DESIGN: the image has no name, and the program starts it by its ID.
// Several test programs build at once, and with Docker's containerd image
// store, moving a name to a newly built image deletes the name and then
// creates it: a container started by name in between fails with "No such
// image", and two builds that finish together fail with "already exists".
// A name per program avoids that too, but each run would then leave
// another named image behind, or, if the image were removed when the
// program ends, take the build cache with it.
var buildImage = sync.OnceValues(func() (string, error) {
	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		return "", err
	}
	defer provider.Close() //nolint:errcheck // Only releases the Docker client; the build reports its own result.
	request := testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context: contextDir(),
			// Without it the image carries this run's session label, and
			// Testcontainers' reaper deletes it, and the build cache with
			// it, when the run ends.
			KeepImage: true,
		},
	}
	// Testcontainers' options carry the build context, less what
	// .dockerignore lists, and Docker Hub's credentials from the Docker
	// configuration, which the base images' pulls use.
	options, err := request.BuildOptions()
	if err != nil {
		return "", err
	}
	if archive, ok := options.Context.(io.Closer); ok {
		defer archive.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	}
	// They always name the image, as [testcontainers.DockerProvider.BuildImage]
	// does; this build must leave it unnamed.
	options.Tags = nil
	response, err := provider.Client().ImageBuild(context.Background(), options.Context, options)
	if err != nil {
		return "", err
	}
	defer response.Body.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	var id string
	err = jsonmessage.DisplayStream(response.Body, io.Discard, jsonmessage.WithAuxCallback(func(m jsonstream.Message) {
		// The classic builder reports each stage's image ID and BuildKit
		// the result's, so the last one is the built image. Other aux
		// data, such as BuildKit's trace, does not decode as a result.
		var result build.Result
		if json.Unmarshal(*m.Aux, &result) == nil && result.ID != "" {
			id = result.ID
		}
	}))
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("the Docker build reported no image ID")
	}
	return id, nil
})

// containerOutput returns the start of c's output, prefixed for an error
// message, or nothing when c is nil or has no output.
func containerOutput(ctx context.Context, c *testcontainers.DockerContainer) string {
	if c == nil {
		return ""
	}
	logs, err := c.Logs(ctx)
	if err != nil {
		return ""
	}
	defer logs.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	out, _ := io.ReadAll(io.LimitReader(logs, logLimit))
	if len(out) == 0 {
		return ""
	}
	return "\nemulator output:\n" + string(out)
}

// contextDir returns the image's build context, google-emulator/ at the
// repository root, found from this file's path.
func contextDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "..", "..", "google-emulator")
}
