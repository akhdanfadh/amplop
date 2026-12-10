package setup

import (
	"context"

	"amplop/internal/identity/account"
)

// Storage keeps the first-admin claim.
type Storage interface {
	// ReadSetup returns whether an administrator exists.
	ReadSetup(ctx context.Context) (State, error)

	// UpdateSetup locks user writes, reads setup state, then calls update.
	// It saves the returned administrator only if update and the write succeed.
	UpdateSetup(ctx context.Context, update func(State) (Admin, error)) (account.User, error)
}
