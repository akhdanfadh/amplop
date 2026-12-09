package account

import "context"

// Storage keeps local users.
type Storage interface {
	// ReadCredentials finds an account by its exact email, as
	// [emailaddress.Parse] returns it.
	// A missing account returns [ErrUserNotFound].
	ReadCredentials(ctx context.Context, email string) (Credentials, error)
}
