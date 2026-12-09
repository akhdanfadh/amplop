package main

import (
	"log/slog"
	"os"

	"amplop/internal/server"
)

const openAPIPerm = 0o644 // new files: owner writes, everyone reads

// exportOpenAPI writes the OpenAPI document to path without starting a listener.
func exportOpenAPI(path string, logger *slog.Logger) error {
	doc, err := server.Contract(logger)
	if err != nil {
		return err
	}
	return os.WriteFile(path, doc, openAPIPerm)
}
