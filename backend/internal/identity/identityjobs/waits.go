package identityjobs

import (
	"time"

	"amplop/internal/infra/dbosutil"
)

// Waits holds how long the identity area's jobs wait and how they retry their
// steps. [DefaultWaits] returns amplop's values; a test shortens them.
type Waits struct {
	// LinkRetries retries the send of a password reset link.
	LinkRetries dbosutil.Retries
	// NoticeRetries retries the send of a notice, the recovery notice's, the
	// password changed notice's, the system email change notice's, and the
	// restore notice's, inside the step that sends it, which DBOS does not
	// retry.
	NoticeRetries dbosutil.Retries
	// StorageRetries retries the list of administrators of the recovery notice
	// and of the system email change notice, the latter's delete of the
	// replaced settings, and the restore notice's give up, each inside its step,
	// which DBOS does not retry.
	StorageRetries dbosutil.Retries
	// DiscardDelay is how long the system email change notice waits before
	// trying again to delete the replaced settings, when StorageRetries ran
	// out.
	DiscardDelay time.Duration
	// GiveUpDelay is how long the restore notice waits before trying again to
	// record an email that did not go, when StorageRetries ran out.
	GiveUpDelay time.Duration
}

// DefaultWaits returns amplop's waits and retry policies. Each retry policy
// holds for one run of a worker; a wait is saved with its run.
func DefaultWaits() Waits {
	return Waits{
		// About 5 minutes, 1, 2, then 2 minutes: the member is waiting on the
		// page, and after that asking again does better than a late link.
		// A retry makes no new link, so a request counts once toward the
		// account's limits, except in the two cases that
		// passwordreset/README.md names.
		LinkRetries: dbosutil.Retries{Attempts: 3, Base: time.Minute, Ceiling: 2 * time.Minute},
		// About half an hour, 1, 2, 4, 8, then 15 minutes, enough for a mail
		// server's restart or a short outage: no one waits for a notice,
		// and a late one still tells.
		NoticeRetries: dbosutil.Retries{Attempts: 5, Base: time.Minute, Ceiling: 15 * time.Minute},
		// About 5 minutes, 1, 2, 4, 8, 16, 32 seconds, then 1 minute 4 times:
		// a blip passes at once, and a database restart or failover in time.
		// A notice to every administrator sends nothing if its list fails.
		StorageRetries: dbosutil.Retries{Attempts: 10, Base: time.Second, Ceiling: time.Minute},
		// The replaced password must not stay for good, e.g. while the database
		// is down. amplop's choice.
		DiscardDelay: 15 * time.Minute,
		// The email must not count as on its way for good, e.g. while the
		// database is down. amplop's choice.
		GiveUpDelay: 15 * time.Minute,
	}
}
