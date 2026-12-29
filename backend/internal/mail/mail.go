// Package mail builds the mail area: connected mailboxes and what is in
// them.
package mail

import (
	"context"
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
	"amplop/internal/mail/messagecontent/folder"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/encryption"
)

// Area is the mail area, built: its operations and its jobs, each ready to
// be mounted, its check for missing content, and the accounts whose stored
// tokens a check of the keys reads.
type Area struct {
	mountAPI       func(api *httpapi.API)
	mountJobs      func(w *dbosutil.Worker, waits mailjobs.Waits) error
	messageContent *messagecontent.Service
	accounts       *connectedaccount.Service
}

// New builds the mail area on the database behind pool, saving its jobs
// through client. It builds every feature once and does no I/O: it opens
// no connection and no file, and asks nothing of the database, Gmail, the
// content store or the search index.
//
// keys seals and opens stored tokens, content holds message content, and
// index is the search index. gmail is the Google client, built with or
// without credentials: without them Gmail is not offered. Its services
// count expiries by now and log to logger.
func New(pool *pgxpool.Pool, client *dbosutil.Client, keys *encryption.Keyring, gmail *google.Client, content *folder.Store, index *meilisearch.Index, now func() time.Time, logger *slog.Logger) *Area {
	jobClient := mailjobs.NewClient(client)
	db := mailstore.New(pool, jobClient)

	accounts := connectedaccount.New(db, keys, gmail, now)
	syncs := mailsync.New(db, accounts, jobClient, gmail, now, logger)
	outgoingMessages := outgoingmessage.New(db, accounts, gmail, now)
	messageContent := messagecontent.New(db, accounts, syncs, content, gmail, now, logger)
	conversations := conversation.New(db, accounts, syncs, gmail, logger)
	searches := search.New(db, messageContent, index)
	labels := label.New(db, accounts, syncs, gmail, logger)

	return &Area{
		mountAPI: func(api *httpapi.API) {
			mailapi.Register(api, accounts, syncs, outgoingMessages, messageContent, conversations, searches, labels, logger)
		},
		mountJobs: func(w *dbosutil.Worker, waits mailjobs.Waits) error {
			return mailjobs.Register(w, accounts, syncs, outgoingMessages, messageContent, searches, content, waits, logger)
		},
		messageContent: messageContent,
		accounts:       accounts,
	}
}

// ContentMissing reports whether the content store holds nothing while the
// database names content in it. A store that can't be listed is logged and
// not reported missing. It returns the database's error, or ctx's.
func (a *Area) ContentMissing(ctx context.Context) (bool, error) {
	return a.messageContent.ContentMissing(ctx)
}

// MountAPI adds mail's operations to api.
func (a *Area) MountAPI(api *httpapi.API) { a.mountAPI(api) }

// MountJobs adds mail's jobs to w, waiting and retrying as waits says. It
// returns the error [mailjobs.Register] returns.
func (a *Area) MountJobs(w *dbosutil.Worker, waits mailjobs.Waits) error {
	return a.mountJobs(w, waits)
}

// StoredSecrets returns the area's stored secrets that a check of the keys
// counts, as each feature's StoredSecrets chooses them. It returns the
// storage's error.
func (a *Area) StoredSecrets(ctx context.Context) ([]encryption.StoredSecret, error) {
	return a.accounts.StoredSecrets(ctx)
}
