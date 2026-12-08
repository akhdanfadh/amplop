package main

import (
	"log/slog"
	"os"

	"amplop/internal/infra/httpapi"
)

const exportPerm = 0o644 // new files: owner writes, everyone reads

// export writes the OpenAPI document to path without starting a listener.
func export(path string, logger *slog.Logger) error {
	doc, err := httpapi.New(logger, httpapi.Services{}).OpenAPI()
	if err != nil {
		return err
	}
	return os.WriteFile(path, doc, exportPerm)
}
