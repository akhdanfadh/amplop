package mailstore

import (
	"context"
	"fmt"
	"math"
	"slices"

	"amplop/internal/mail/mailstore/sqlc"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
)

// duePage is how many messages [DB.AccountsWithDueBodies] lists at once,
// amplop's choice: more than a minute's new mail, so one page usually
// names every account.
const duePage = 100

// AccountsWithDueBodies returns, in ID order, the accounts whose member
// is active, which need no reconnect, whose full sync is complete, and for
// which [DB.MessagesNeedingBodies] lists at least one message for filter.
func (db *DB) AccountsWithDueBodies(ctx context.Context, filter messagecontent.DueFilter) ([]int64, error) {
	accounts, err := sqlc.New(db.pool).ListAccountsFetchingBodies(ctx)
	if err != nil {
		return nil, fmt.Errorf("list accounts fetching bodies: %w", err)
	}

	var due []int64
	for len(accounts) > 0 {
		page, err := db.messagesNeedingBodies(ctx, accounts, filter, duePage)
		if err != nil {
			return nil, err
		}
		for _, message := range page {
			due = append(due, message.AccountID)
		}
		if len(page) < duePage {
			break
		}
		// A full page may end inside an account that has more due, which hides
		// the accounts after it: go on with those.
		last := page[len(page)-1].AccountID
		accounts = slices.DeleteFunc(accounts, func(id int64) bool { return id >= last })
	}
	slices.Sort(due)
	return slices.Compact(due), nil
}

// MessagesNeedingBodies returns up to limit of account accountID's
// messages without parts that filter keeps, newest first.
func (db *DB) MessagesNeedingBodies(ctx context.Context, accountID int64, filter messagecontent.DueFilter, limit int) ([]messagecontent.Message, error) {
	return db.messagesNeedingBodies(ctx, []int64{accountID}, filter, limit)
}

// messagesNeedingBodies returns up to limit of accounts' messages without
// parts that filter keeps, the account with the highest ID first and each
// account's newest first.
func (db *DB) messagesNeedingBodies(ctx context.Context, accounts []int64, filter messagecontent.DueFilter, limit int) ([]messagecontent.Message, error) {
	rows, err := sqlc.New(db.pool).ListMessagesNeedingBodies(ctx, sqlc.ListMessagesNeedingBodiesParams{
		ConnectedAccountIds: accounts,
		Since:               filter.Since,
		FailedSince:         filter.FailedSince,
		ExcludedRoles:       roleTexts(filter.ExcludedRoles),
		MaxMessages:         int32(min(limit, math.MaxInt32)),
	})
	if err != nil {
		return nil, fmt.Errorf("list messages needing bodies: %w", err)
	}
	pending := make([]messagecontent.Message, len(rows))
	for i, row := range rows {
		pending[i] = messagecontent.Message{ID: row.ID, AccountID: row.ConnectedAccountID, ProviderID: row.ProviderMessageID}
	}
	return pending, nil
}

// roleTexts returns roles as the text mailboxes.role holds, never nil, so
// an empty list excludes nothing rather than reading as NULL.
func roleTexts(roles []mailsync.Role) []string {
	texts := make([]string, len(roles))
	for i, role := range roles {
		texts[i] = string(role)
	}
	return texts
}
