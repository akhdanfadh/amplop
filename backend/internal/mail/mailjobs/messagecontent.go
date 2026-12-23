package mailjobs

import (
	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/messagecontent"
)

// addUnusedContentCleanup adds the cleanup of message content no message
// uses with messageContent. It returns DBOS's error saving its schedule.
func addUnusedContentCleanup(w *dbosutil.Worker, messageContent *messagecontent.Service) error {
	// Daily: each run lists the whole content store. searchRebuildCron
	// keeps the nightly rebuild off its hour.
	return w.AddCleanup("unused-message-content", messageContent.DeleteUnusedContent, dbosutil.Daily)
}
