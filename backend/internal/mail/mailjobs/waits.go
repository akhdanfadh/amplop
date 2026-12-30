package mailjobs

import (
	"time"

	"amplop/internal/infra/dbosutil"
)

// Waits holds how long the mail area's jobs wait and how they retry their
// steps. [DefaultWaits] returns amplop's values; a test shortens them.
type Waits struct {
	// CheckDelay is how long the send job waits after an unanswered send
	// before looking for the message in Sent.
	CheckDelay time.Duration
	// GiveUpDelay is how long the send job waits before trying again to
	// end a message whose give up step kept failing.
	GiveUpDelay time.Duration
	// SendRetries retries the send job's steps that call Gmail, and its
	// give up step.
	SendRetries dbosutil.Retries
	// CheckRetries retries the send job's look for the message in Sent.
	CheckRetries dbosutil.Retries
	// RevokeRetries retries the revocation of a disconnected account's
	// token, and the discard of it.
	RevokeRetries dbosutil.Retries
	// ContentRetries retries the deletion of message content from the
	// store.
	ContentRetries dbosutil.Retries
	// SearchRetries retries the steps that write to the search index.
	SearchRetries dbosutil.Retries
	// SyncRetries retries a sync's steps, within each step.
	SyncRetries dbosutil.Retries
}

// DefaultWaits returns amplop's waits and retry policies. Each retry policy
// holds for one run of a worker; a wait is saved with its run.
func DefaultWaits() Waits {
	return Waits{
		// Long enough for a request Gmail is still working on to land in
		// Sent first. Google promises no bound; this is amplop's choice.
		CheckDelay: 2 * time.Minute,
		// The message must not stay waiting or sending for good, e.g. while
		// the database is down. amplop's choice.
		GiveUpDelay: 15 * time.Minute,
		// About a minute, 2, 4, 8, 16, then 30 seconds: the member is
		// waiting on the page, and Gmail's guide asks for exponential
		// backoff from at least a second.
		SendRetries: dbosutil.Retries{Attempts: 5, Base: 2 * time.Second, Ceiling: 30 * time.Second},
		// About 3 minutes, 30 seconds, 1, then 2 minutes: the member already
		// waited for CheckDelay.
		CheckRetries: dbosutil.Retries{Attempts: 3, Base: 30 * time.Second, Ceiling: 2 * time.Minute},
		// About half an hour, 1, 2, 4, 8, then 15 minutes: enough for a
		// short outage at Google, and no one waits for the removal.
		RevokeRetries: dbosutil.Retries{Attempts: 5, Base: time.Minute, Ceiling: 15 * time.Minute},
		// About half an hour, 1, 2, 4, 8, then 15 minutes: enough for the
		// store's restart, and the sweep deletes what is left.
		ContentRetries: dbosutil.Retries{Attempts: 5, Base: time.Minute, Ceiling: 15 * time.Minute},
		// About an hour, 1, 2, 4, 8, then 15 minutes three times: enough for
		// Meilisearch's restart or a short outage, while the member's later
		// runs wait behind the retrying one. Longer when each try first waits
		// for an answer, or for a write to be applied.
		SearchRetries: dbosutil.Retries{Attempts: 7, Base: time.Minute, Ceiling: 15 * time.Minute},
		// About five minutes, 30 seconds, then 1, 2, and 2 minutes: each
		// Gmail call has already retried, for about 15 seconds, a rate limit
		// that passes, so these cover a short outage, at Google or of
		// amplop's database, before the sync fails.
		SyncRetries: dbosutil.Retries{Attempts: 4, Base: 30 * time.Second, Ceiling: 2 * time.Minute},
	}
}
