package main

import (
	"context"
	"io"

	"amplop/internal/infra/config"
	"amplop/internal/server"
	"amplop/internal/util/microtime"
)

// clearLimits runs amplop clear-limits with the database settings alone and
// writes what it cleared to out. It returns an error that says which
// database setting is wrong, or the one of [server.ClearLimits].
func clearLimits(ctx context.Context, out io.Writer) error {
	database, err := config.Database()
	if err != nil {
		return err
	}
	return server.ClearLimits(ctx, database, out, microtime.Now)
}
