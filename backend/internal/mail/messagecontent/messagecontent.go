// Package messagecontent keeps the content of members' messages, i.e. the
// text, attachments and inline images, and shows it.
package messagecontent

import (
	"errors"
	"log/slog"
	"time"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
)

var (
	// ErrMessageNotFound means there is no such synchronized message, e.g.
	// synchronization deleted it while its content was fetched.
	ErrMessageNotFound = errors.New("messagecontent: message not found")
	// ErrPartNotFound means a message has no saved part at a path, or only a
	// multipart there, which has no content of its own.
	ErrPartNotFound = errors.New("messagecontent: message part not found")
)

// Service keeps messages' content, the bytes in a [Store] and the part
// rows that name them in [Storage]. It shows members their messages,
// fetching from the provider what is not stored, and fetches recent
// messages' bodies in the background.
type Service struct {
	storage   Storage
	accounts  *connectedaccount.Service
	syncs     *mailsync.Service
	store     Store
	connector Connector
	now       func() time.Time
	logger    *slog.Logger
}

// New returns the service given storage, the service that hands out
// accounts' access tokens, the one that owns synchronized messages, the
// store that keeps content, the connector it is fetched through, the clock
// that dates failures and counts ages, and a logger for what fails without
// an error to a caller, e.g. a message whose fetch fails for good.
func New(storage Storage, accounts *connectedaccount.Service, syncs *mailsync.Service, store Store, connector Connector, now func() time.Time, logger *slog.Logger) *Service {
	return &Service{storage: storage, accounts: accounts, syncs: syncs, store: store, connector: connector, now: now, logger: logger}
}
