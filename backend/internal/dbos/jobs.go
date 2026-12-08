package dbos

import "time"

// Jobs holds how long the worker's jobs wait and how they retry their
// steps. [DefaultJobs] returns amplop's values; a test shortens them.
type Jobs struct {
	// CheckDelay is how long the send job waits after an unanswered send
	// before looking for the message in Sent.
	CheckDelay time.Duration
	// GiveUpDelay is how long the send job waits before trying again to
	// end a message whose give up step kept failing.
	GiveUpDelay time.Duration
	// SendRetries retries the send job's steps that call Gmail, and its
	// give up step.
	SendRetries Retries
	// CheckRetries retries the send job's look for the message in Sent.
	CheckRetries Retries
	// LinkRetries retries the send of a password reset link.
	LinkRetries Retries
	// NoticeRetries retries the send of a notice: the recovery notice's and
	// the password changed notice's.
	NoticeRetries Retries
	// ListRetries retries the recovery notice's list of administrators.
	ListRetries Retries
	// RevokeRetries retries the revocation of a disconnected account's
	// token, and the discard of it.
	RevokeRetries Retries
	// ContentRetries retries the deletion of message content from the
	// store.
	ContentRetries Retries
	// SearchRetries retries the steps that write to the search index.
	SearchRetries Retries
	// SyncRetries retries a sync's steps, within each step.
	SyncRetries Retries
	// QueuePoll is how often a worker first looks in each of amplop's
	// queues for runs to take, and the shortest wait between looks. DBOS
	// saves it with the queue: a queue saved before keeps its own, except
	// the search queue, which each worker's start saves again.
	QueuePoll time.Duration
	// PauseSchedules makes a worker pause each schedule it saves, before
	// it launches, so none fires on its own, e.g. in a test that fires
	// them itself.
	PauseSchedules bool
}

// DefaultJobs returns amplop's waits and retry policies. Like every policy
// here, each holds for one run of a worker.
func DefaultJobs() Jobs {
	// noticeRetries spans about half an hour, 1, 2, 4, 8, then 15 minutes,
	// enough for a mail server's restart or a short outage. Notices use it:
	// no one waits for them, and a late one still tells.
	noticeRetries := Retries{Attempts: 5, Base: time.Minute, Ceiling: 15 * time.Minute}

	return Jobs{
		// Long enough for a request Gmail is still working on to land in
		// Sent first. Google promises no bound; this is amplop's choice.
		CheckDelay: 2 * time.Minute,
		// The message must not stay waiting or sending for good, e.g. while
		// the database is down. amplop's choice.
		GiveUpDelay: 15 * time.Minute,
		// About a minute, 2, 4, 8, 16, then 30 seconds: the member is
		// waiting on the page, and Gmail's guide asks for exponential
		// backoff from at least a second.
		SendRetries: Retries{Attempts: 5, Base: 2 * time.Second, Ceiling: 30 * time.Second},
		// About 3 minutes, 30 seconds, 1, then 2 minutes: the member already
		// waited for CheckDelay.
		CheckRetries: Retries{Attempts: 3, Base: 30 * time.Second, Ceiling: 2 * time.Minute},
		// About 5 minutes, 1, 2, then 2 minutes: the member is waiting on the
		// page, and after that asking again does better than a late link.
		// Each retry saves a new link, which counts toward the account's
		// limits.
		LinkRetries:   Retries{Attempts: 3, Base: time.Minute, Ceiling: 2 * time.Minute},
		NoticeRetries: noticeRetries,
		// About 5 minutes, 1, 2, 4, 8, 16, 32 seconds, then 1 minute 4 times:
		// a blip passes at once, and a database restart or failover in time.
		// The recovery notice sends nothing if its list fails.
		ListRetries: Retries{Attempts: 10, Base: time.Second, Ceiling: time.Minute},
		// About half an hour, like notices: enough for a short outage at
		// Google, and no one waits for the removal.
		RevokeRetries: noticeRetries,
		// About half an hour, like notices: enough for the store's restart,
		// and the sweep deletes what is left.
		ContentRetries: noticeRetries,
		// About an hour, 1, 2, 4, 8, then 15 minutes three times: enough for
		// Meilisearch's restart or a short outage, while the member's later
		// runs wait behind the retrying one.
		SearchRetries: Retries{Attempts: 7, Base: time.Minute, Ceiling: 15 * time.Minute},
		// About five minutes, 30 seconds, then 1, 2, and 2 minutes: each
		// Gmail call has already retried its own rate limits for about 15
		// seconds, so these cover a short outage, at Google or of amplop's
		// database, before the sync fails.
		SyncRetries: Retries{Attempts: 4, Base: 30 * time.Second, Ceiling: 2 * time.Minute},
		// DBOS's own default.
		QueuePoll: time.Second,
	}
}
