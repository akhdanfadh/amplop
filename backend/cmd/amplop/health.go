package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"amplop/internal/infra/config"
)

// The addresses the checks ask on the copy.
const (
	healthPath = "/api/v0/health" // answers while the process runs
	readyPath  = "/api/v0/ready"  // answers 200 only while the copy is ready
)

// healthTimeout bounds one check.
//
// DESIGN: It stays below the image's HEALTHCHECK timeout, so a slow server
// reports unhealthy instead of the check being killed.
const healthTimeout = 3 * time.Second

// checkCopy requests path, one of the two health checks, on the address
// amplop start listens on, giving up after timeout. Returns nil if it answers
// 200, or an error naming what failed.
func checkCopy(ctx context.Context, path string, timeout time.Duration) error {
	addr, err := config.HTTPAddr()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// An all-interfaces address such as 0.0.0.0:8080 dials this machine,
	// as net.Dial documents; Go falls back from [::] to 0.0.0.0 itself.
	url := "http://" + addr + path
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// A plain transport ignores HTTP_PROXY, which Docker can set in a
	// container: the check must reach this server, not a proxy.
	client := &http.Client{Transport: &http.Transport{}}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("health check: %w", err)
	}
	defer response.Body.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("health check: %s answered HTTP %d", url, response.StatusCode)
	}
	return nil
}
