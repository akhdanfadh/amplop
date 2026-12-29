package main

import (
	"context"
	"io"

	"amplop/internal/infra/config"
	"amplop/internal/server"
	"amplop/internal/util/microtime"
)

// recordRestore runs amplop record-restore with the database settings alone
// and writes what comes next to out. It returns an error that says which
// database setting is wrong, or the one of [server.RecordRestore].
func recordRestore(ctx context.Context, out io.Writer) error {
	database, err := config.Database()
	if err != nil {
		return err
	}
	return server.RecordRestore(ctx, database, out, microtime.Now)
}
