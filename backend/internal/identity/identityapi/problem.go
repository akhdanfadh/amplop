package identityapi

import (
	"fmt"

	"amplop/internal/identity/account"
	"amplop/internal/infra/httpapi"
)

// invalidPasswordProblem returns the 422 for a password
// [account.ValidatePassword] rejects at location, e.g. "body.password".
func invalidPasswordProblem(location string) *httpapi.Problem {
	// Huma's own length failure reads the same, so the response does not
	// depend on which check rejected the password.
	message := fmt.Sprintf("Use %d to %d characters.", account.PasswordMinLength, account.PasswordMaxLength)
	return httpapi.InvalidInput(httpapi.InputError{Location: location, Message: message})
}

// linkEmailMismatchProblem returns the 422 for an emailed link given with
// another email than the one it was sent to, on body.email.
func linkEmailMismatchProblem() *httpapi.Problem {
	// It names no address: the person typing may not own the link.
	return httpapi.InvalidInput(httpapi.InputError{Location: "body.email", Message: "Enter the email address this link was sent to."})
}
