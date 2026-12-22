// Package servertest runs amplop for tests that talk to it over HTTP: real
// copies, built as [server.Run] builds them, on a PostgreSQL database of
// the test's own, with real Meilisearch and SeaweedFS. A test sets up a
// deployment (a database, a clock, and Gmail) with [NewDeployment], and
// starts copies of amplop on it in any role with [Deployment.StartCopy],
// one or several, each with settings of its own. Every answer its clients
// receive is checked against the API spec.
// Docker must be running; without it the tests fail rather than skip.
//
// DESIGN: The kit's work returns errors and needs no test, so what a test
// program shares, e.g. the template database with accounts made through
// the API, is made once, on the first test that asks for it, with
// [sync.OnceValues]; a run of a few tests pays only for what they use.
// The functions a test calls wrap that work and fail the test instead.
package servertest

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/testcontainers/testcontainers-go"
	tcmeilisearch "github.com/testcontainers/testcontainers-go/modules/meilisearch"
	"github.com/testcontainers/testcontainers-go/wait"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/testkit/deployimage"
	"amplop/internal/testkit/tlstest"
	"amplop/internal/util/microtime"
)

// maxConnections is the test PostgreSQL's max_connections. Tests run side
// by side, each with an API copy's pool and DBOS client's, a worker's
// pools, and the kit's own; PostgreSQL's default of 100 leaves room for
// about three.
const maxConnections = 1000

// The object store's admin identity. SeaweedFS takes it from these
// variables when it has no S3 configuration file.
const (
	storeAccessKeyID     = "amplop-test"
	storeSecretAccessKey = "amplop-test-secret"
)

// seaweedfsArgs are the compose files' command for SeaweedFS.
var seaweedfsArgs = []string{"mini", "-dir=/data", "-master.telemetry=false", "-vector=false"}

// outsideSystems are the program's Meilisearch and SeaweedFS.
type outsideSystems struct {
	searchURL string
	searchKey string
	store     *url.URL // SeaweedFS's S3 address
}

// outside returns the program's Meilisearch and SeaweedFS, waiting for
// [Main] to have started them.
var outside func() (outsideSystems, error)

// startFraction is where every test clock starts past the whole second.
// Cutting or rounding it to the millisecond or the second changes it, so
// a server test sees any such loss of precision on every run.
const startFraction = 987_654 * time.Microsecond

// programTime returns the time every test's clock starts at: amplop's
// clock at the first call, in UTC, with its fraction of a second set to
// [startFraction]. A test's database holds rows the "with users" template
// saved a minute before it.
var programTime = sync.OnceValue(func() time.Time {
	return microtime.Now().UTC().Truncate(time.Second).Add(startFraction)
})

// Main runs a test program's tests with amplop's outside systems. A
// package's TestMain calls it:
//
//	func TestMain(m *testing.M) {
//		servertest.Main(m)
//	}
//
// It counts time in UTC, as amplop's main does, puts Gin in its test mode,
// makes the program's test certificate authority the trusted one
// ([tlstest.TrustCA]), starts Meilisearch and SeaweedFS in the images
// deploy/compose.yaml runs while [postgrestest.Main] starts PostgreSQL
// with room for tests side by side, runs the tests, and stops the
// containers. It stops the test program if any of them cannot be set up.
func Main(m *testing.M) {
	// 1. Count time in UTC before any test reads the clock: DBOS names its
	// scheduled runs after their local time, and two workers in one
	// program must not set the zone while the other runs.
	time.Local = time.UTC
	// Gin's mode for tests: debug mode, its default, prints every route
	// for each server a test starts.
	gin.SetMode(gin.TestMode)

	// 2. Trust the test authority before anything loads the system's
	// certificates.
	remove, err := tlstest.TrustCA()
	if err != nil {
		log.Fatal(err)
	}
	defer remove()

	// Start Meilisearch and SeaweedFS while PostgreSQL starts.
	started := make(chan struct{})
	var systems outsideSystems
	var stops []func()
	var startErr error
	go func() {
		defer close(started)
		systems, stops, startErr = startOutside(context.Background())
	}()
	outside = sync.OnceValues(func() (outsideSystems, error) {
		<-started
		return systems, startErr
	})
	defer func() {
		<-started
		for _, stop := range stops {
			stop()
		}
	}()

	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), logger)
		},
		MaxConnections: maxConnections,
	})
}

// startOutside starts Meilisearch and SeaweedFS and returns where they
// answer, with functions that stop each started container, also when one
// fails to start.
func startOutside(ctx context.Context) (outsideSystems, []func(), error) {
	var stops []func()
	stopper := func(name string, c testcontainers.Container) func() {
		return func() {
			if err := testcontainers.TerminateContainer(c); err != nil {
				log.Printf("stop %s: %v", name, err)
			}
		}
	}

	image, err := deployimage.Ref("meilisearch")
	if err != nil {
		return outsideSystems{}, stops, err
	}
	key := rand.Text()
	search, err := tcmeilisearch.Run(ctx, image, tcmeilisearch.WithMasterKey(key))
	if search != nil {
		stops = append(stops, stopper("Meilisearch", search))
	}
	if err != nil {
		return outsideSystems{}, stops, fmt.Errorf("start Meilisearch (is Docker running?): %w", err)
	}
	searchURL, err := search.Address(ctx)
	if err != nil {
		return outsideSystems{}, stops, fmt.Errorf("Meilisearch address: %w", err)
	}

	image, err = deployimage.Ref("seaweedfs")
	if err != nil {
		return outsideSystems{}, stops, err
	}
	store, err := testcontainers.Run(ctx, image,
		testcontainers.WithCmd(seaweedfsArgs...),
		testcontainers.WithEnv(map[string]string{
			"AWS_ACCESS_KEY_ID":     storeAccessKeyID,
			"AWS_SECRET_ACCESS_KEY": storeSecretAccessKey,
		}),
		testcontainers.WithExposedPorts("8333/tcp"),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/healthz").WithPort("8333/tcp")),
	)
	if store != nil {
		stops = append(stops, stopper("SeaweedFS", store))
	}
	if err != nil {
		return outsideSystems{}, stops, fmt.Errorf("start SeaweedFS (is Docker running?): %w", err)
	}
	endpoint, err := store.PortEndpoint(ctx, "8333/tcp", "http")
	if err != nil {
		return outsideSystems{}, stops, fmt.Errorf("SeaweedFS address: %w", err)
	}
	storeURL, err := url.Parse(endpoint)
	if err != nil {
		return outsideSystems{}, stops, fmt.Errorf("SeaweedFS address: %w", err)
	}
	return outsideSystems{searchURL: searchURL, searchKey: key, store: storeURL}, stops, nil
}

// newName returns a name no other test uses, of lowercase letters and
// digits, always 26 characters long.
func newName() string {
	return strings.ToLower(rand.Text())
}
