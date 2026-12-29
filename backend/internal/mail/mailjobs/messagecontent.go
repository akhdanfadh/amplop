package mailjobs

import (
	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/messagecontent"
)

// unusedContentCleanup is the name of the cleanup of message content no
// message uses.
const unusedContentCleanup = "unused-message-content"

// addUnusedContentCleanup adds [unusedContentCleanup] with messageContent. It
// returns DBOS's error saving its schedule.
func addUnusedContentCleanup(w *dbosutil.Worker, messageContent *messagecontent.Service) error {
	// Daily: each run lists the whole content store. searchRebuildCron
	// keeps the nightly rebuild off its hour.
	return w.AddCleanup(unusedContentCleanup, messageContent.DeleteUnusedContent, dbosutil.Daily)
}
