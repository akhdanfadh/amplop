package identity

import (
	"amplop/internal/identity/identityjobs"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
)

// RestoreSteps returns what identity does to a restored database before
// amplop uses it: no reset link that waited at the backup is sent.
func RestoreSteps() postgres.RestoreSteps {
	return dbosutil.RestoreSteps(identityjobs.CancelRestoredRuns, nil)
}
