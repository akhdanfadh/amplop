package main

import (
	"context"
	"io"

	"amplop/internal/infra/config"
	"amplop/internal/server"
	"amplop/internal/util/microtime"
)

// startMaintenance runs amplop start-maintenance with the database settings
// alone and writes what it did to out. It returns an error that says which
// database setting is wrong, or the one of [server.StartMaintenance].
func startMaintenance(ctx context.Context, out io.Writer) error {
	database, err := config.Database()
	if err != nil {
		return err
	}
	return server.StartMaintenance(ctx, database, out, microtime.Now)
}
