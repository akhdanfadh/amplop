// Package mail builds the mail area: connected mailboxes and what is in
// them. [New] builds every feature once; a role then mounts what it runs,
// the HTTP operations with [Area.MountAPI] or the background jobs with
// [Area.MountJobs].
//
// DESIGN: [New] does no I/O: it opens no connection and no file, and asks
// nothing of the database, Gmail, the content store or the search index.
// So amplop export-openapi builds the area with no database behind it, to
// describe the operations, and a role that mounts one half builds the
// other at no cost.
package mail

import (
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/conversation"
	"amplop/internal/mail/label"
	"amplop/internal/mail/mailapi"
	"amplop/internal/mail/mailjobs"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/s3"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/encryption"
)

// Area is the mail area, built: every feature's services, ready to be
// mounted.
type Area struct {
	api    mailapi.Services
	jobs   mailjobs.Services
	logger *slog.Logger
}

// New builds the mail area on the database behind pool, saving its jobs
// through client. keys seals and opens stored tokens, content holds
// message content, and index is the search index. gmail is the Google
// client; nil leaves every feature that calls Gmail unbuilt, so Gmail is
// not offered. Its services count expiries by now and log to logger.
func New(pool *pgxpool.Pool, client *dbosutil.Client, keys *encryption.Keyring, gmail *google.Client, content *s3.Store, index *meilisearch.Index, now func() time.Time, logger *slog.Logger) *Area {
	jobClient := mailjobs.NewClient(client)
	db := mailstore.New(pool, jobClient)

	// Shared by several features.
	accounts := connectedaccount.NewService(db, keys, now)
	indexer := search.NewIndexer(index, db, messagecontent.NewTexts(content, db))

	area := &Area{
		api: mailapi.Services{
			ConnectedAccounts: accounts,
			OutgoingMessages:  outgoingmessage.NewService(db, accounts, now),
			Syncs:             mailsync.NewService(db, jobClient, now),
			Conversations:     conversation.NewService(db, google.WebApp{}),
			Search:            search.NewSearcher(index, db),
			// Without Gmail, content is read from the store alone.
			MessageContent: messagecontent.NewReader(content, db, nil),
		},
		jobs: mailjobs.Services{
			ConnectStateCleanup:   connectedaccount.NewStateCleanup(db, now),
			MessageContent:        content,
			MessageContentCleanup: messagecontent.NewCleanup(content, db, now),
			SearchIndex:           indexer,
			SearchRebuild:         search.NewRebuild(index, db, indexer),
		},
		logger: logger,
	}

	// Asked of the concrete pointer, once. A Gmail field left unset is a nil
	// interface, which the operations and the jobs read as "Gmail is not
	// set up": Gmail is not offered, and removals saved while a client was
	// configured wait for one. A nil service stored in a field would pass
	// their nil checks.
	if gmail != nil {
		area.addGmail(db, keys, accounts, gmail, content, now)
	}
	return area
}

// addGmail builds the features that call Gmail through gmail, which is
// not nil, and sets them in a's services.
func (a *Area) addGmail(db *mailstore.DB, keys *encryption.Keyring, accounts *connectedaccount.Service, gmail *google.Client, content *s3.Store, now func() time.Time) {
	// One Access for every Gmail service the process runs: it keeps each
	// account's access token in memory.
	access := connectedaccount.NewAccess(db, keys, gmail, now)
	fetcher := messagecontent.NewFetcher(messagecontent.NewContents(content, db), db, gmail, access, now, a.logger)

	a.api.Connections = connectedaccount.NewConnections(db, accounts, gmail, now)
	// Content a member opens before the worker stored it is fetched in the
	// request, at this process's own Gmail pace.
	a.api.MessageContent = messagecontent.NewReader(content, db, fetcher)
	a.api.ConversationActions = conversation.NewActionService(db, access, gmail, a.logger)
	a.api.Labels = label.NewService(db, access, gmail, a.logger)

	a.jobs.AccountRemovals = connectedaccount.NewRemovals(db, keys, gmail)
	a.jobs.OutgoingMessages = outgoingmessage.NewSending(db, access, gmail, now)
	a.jobs.FullSyncs = mailsync.NewFullSync(db, gmail, access, now)
	a.jobs.Polls = mailsync.NewPoll(db, gmail, access, now)
	a.jobs.SyncSchedule = mailsync.NewSchedule(db, gmail, access, now)
	a.jobs.MessageBodies = fetcher
}

// MountAPI adds mail's operations to api.
func (a *Area) MountAPI(api *httpapi.API) {
	mailapi.Register(api, a.api, a.logger)
}

// MountJobs adds mail's jobs to w, waiting and retrying as waits says. It
// returns the error [mailjobs.Register] returns.
func (a *Area) MountJobs(w *dbosutil.Worker, waits mailjobs.Waits) error {
	return mailjobs.Register(w, a.jobs, waits, a.logger)
}
