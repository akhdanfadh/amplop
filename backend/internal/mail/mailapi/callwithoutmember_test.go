package mailapi

import "context"

// The calls below prove that the lint rule callWithoutMember
// (internal/gorules) still refuses a handler's call that passes no member,
// so they are written as a handler writes them. Nothing runs them:
// golangci-lint reads them, and each carries an exception. When the rule
// stops matching one, nolintlint reports its exception as unused and the
// lint run fails. Repair the rule then, and keep the exception: make fix
// deletes an unused one, and the failure with it.
func _(ctx context.Context, h connectedAccountHandler, s searchHandler, accountID int64) {
	_, _ = h.accounts.Token(ctx, accountID)          //nolint:gocritic // One argument after the context.
	_ = h.accounts.AfterRefusal(ctx, accountID, nil) //nolint:gocritic // More than one.
	_, _ = s.searches.OwnersToRebuild(ctx)           //nolint:gocritic // None.
}
