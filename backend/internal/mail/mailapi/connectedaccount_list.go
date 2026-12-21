package mailapi

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/util/duration"
)

type connectedAccounts struct {
	Accounts []listedAccount `json:"accounts" nullable:"false" doc:"Oldest first."`
	// SyncStopped is the whole amplop's, not an account's.
	SyncStopped bool `json:"syncStopped"`
}

// TransformSchema describes syncStopped with [mailsync.StoppedAfter].
func (connectedAccounts) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["syncStopped"].Description = fmt.Sprintf(
		"Whether syncing has stopped on this amplop: no run of the every-minute sync schedule succeeded in the last %s, e.g. as no worker runs. Only an administrator can fix it.",
		duration.Words(mailsync.StoppedAfter))
	return s
}

// listedAccount is a [connectedAccount] with where its sync stands.
//
// NOTE: Huma documents no field of an embedded struct whose type is
// unexported, so the fields are repeated rather than embedded.
type listedAccount struct {
	ID                  int64                         `json:"id"`
	Provider            connectedaccount.ProviderName `json:"provider" enum:"gmail"`
	Email               string                        `json:"email"`
	NeedsReconnectSince *time.Time                    `json:"needsReconnectSince" nullable:"true" doc:"When Google stopped accepting the account's permission; null until it does. Reconnecting clears it."`
	Status              connectedaccount.Status       `json:"status" enum:"usable,needs-reconnect,token-unreadable" doc:"Whether amplop can use the account, as far as it knows now. usable: the saved permission opens and Google has not refused it, which it may still do at the next use. needs-reconnect: Google stopped accepting its permission, since needsReconnectSince. token-unreadable: no key amplop has opens the permission it saved, e.g. after a server key was lost; checked at each read, so restoring the key makes it usable again. Reconnecting fixes either."`
	CreatedAt           time.Time                     `json:"createdAt"`
	Name                *string                       `json:"name" nullable:"true" doc:"What the member calls the account, shown instead of its email; null until they choose one."`
	Color               int                           `json:"color" minimum:"1" maximum:"8" doc:"The account's colour, one of eight the web app defines, given at connect: the lowest the member's other accounts use least."`
	Sync                accountSync                   `json:"sync"`
	// Listed here, so every client offers only what the server accepts
	// instead of restating its rule (AGENTS.md, "API contract").
	AllowedActions []connectedaccount.Action `json:"allowedActions" nullable:"false" doc:"What the member can ask of this account now: sync (Sync Account Now), send (Send Message, Reply to Message, and Send Message Again from it), change-mail (Apply Conversation Action and Change Conversations on its conversations, and Create Label, Edit Label, and Delete Label in it), reconnect (Reconnect Account), rename (Rename Account), and disconnect (Disconnect Account). sync is missing while the account needs reconnecting, send and change-mail while its status is not usable, and sync, send, change-mail, and reconnect while its provider is not offered (see List Account Providers). A listed action can still be refused when the account or the instance's settings changed since this read. Clients ignore values they don't know."`
}

// TransformSchema lists allowedActions' values from [connectedaccount.Actions].
func (listedAccount) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	values := make([]any, 0, len(connectedaccount.Actions))
	for _, action := range connectedaccount.Actions {
		values = append(values, string(action))
	}
	s.Properties["allowedActions"].Items.Enum = values
	return s
}

// listedAccountOf returns account with report, its sync, in the response's
// shape; offered says whether its provider is offered.
func listedAccountOf(account connectedaccount.Account, report mailsync.Report, offered bool) listedAccount {
	return listedAccount{
		ID:                  account.ID,
		Provider:            account.Provider,
		Email:               account.Email,
		NeedsReconnectSince: account.NeedsReconnectSince,
		Status:              account.Status,
		CreatedAt:           account.CreatedAt,
		Name:                accountName(account),
		Color:               account.Color,
		Sync:                accountSyncOf(report),
		AllowedActions:      account.AllowedActions(offered),
	}
}

func registerConnectedAccountList(api *httpapi.API, handler connectedAccountHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "listConnectedAccounts",
		Method:      http.MethodGet,
		Path:        connectedAccountsPath,
		Summary:     "List Connected Accounts",
		Tags:        []string{tagConnectedAccounts},
		Description: "Lists the signed-in account's connected Gmail accounts, each with where its sync stands, and whether syncing has stopped on this amplop.",
	}, handler.handleListConnectedAccounts)
}

func (h connectedAccountHandler) handleListConnectedAccounts(ctx context.Context, _ *struct{}) (*httpapi.Output[connectedAccounts], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID

	// 1. List the member's accounts, which says whose sync states may be
	// read.
	accounts, err := h.accounts.List(ctx, memberID)
	if err != nil {
		return nil, err
	}

	// 2. Read their sync states. mailsync depends on connectedaccount, so
	// the two reads are composed here.
	ids := make([]int64, len(accounts))
	for i, account := range accounts {
		ids[i] = account.ID
	}
	reports, err := h.syncs.Reports(ctx, ids)
	if err != nil {
		return nil, err
	}
	stopped, err := h.syncs.Stopped(ctx)
	if err != nil {
		return nil, err
	}

	// 3. Pair them; an account disconnected between the reads has no sync
	// state left, and is left out.
	byAccount := make(map[int64]mailsync.Report, len(reports))
	for _, report := range reports {
		byAccount[report.AccountID] = report
	}
	listed := connectedAccounts{Accounts: make([]listedAccount, 0, len(accounts)), SyncStopped: stopped}
	for _, account := range accounts {
		report, ok := byAccount[account.ID]
		if !ok {
			continue
		}
		listed.Accounts = append(listed.Accounts, listedAccountOf(account, report, h.providers.offered(account.Provider)))
	}
	return httpapi.Data(listed), nil
}

// accountProviders is which providers members can connect accounts with.
type accountProviders struct {
	Offered []connectedaccount.ProviderName `json:"offered" nullable:"false" enum:"gmail" doc:"Providers an account can be connected or reconnected with now. Gmail only while an administrator has set up a Google client; empty when none is offered."`
}

func registerAccountProviders(api *httpapi.API, handler connectedAccountHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "listAccountProviders",
		Method:      http.MethodGet,
		Path:        connectedAccountsPath + "/providers",
		Summary:     "List Account Providers",
		Tags:        []string{tagConnectedAccounts},
		Description: "Lists the providers the signed-in account can connect email accounts with, which depend on the instance's settings.",
	}, handler.handleListAccountProviders)
}

func (h connectedAccountHandler) handleListAccountProviders(_ context.Context, _ *struct{}) (*httpapi.Output[accountProviders], error) {
	providers := accountProviders{Offered: []connectedaccount.ProviderName{}}
	if h.providers.offered(connectedaccount.ProviderGmail) {
		providers.Offered = append(providers.Offered, connectedaccount.ProviderGmail)
	}
	return httpapi.Data(providers), nil
}
