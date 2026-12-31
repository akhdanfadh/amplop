package identityapi

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/sensitive"
)

const invalidPasswordType = httpapi.ProblemPrefix + "invalid-password"

// invalidPasswordMessage is both the detail and the field message, so a form
// that shows only the field loses nothing.
const invalidPasswordMessage = "The password is incorrect. Enter the one you sign in with."

// passwordProofOverview is the API overview's paragraph on the writes that ask
// for the password.
const passwordProofOverview = `A write whose body has currentPassword asks for the signed-in account's
current password, e.g. before it lets someone in or takes someone's access
away. Where the field is optional, its description says when it is needed. A
wrong one answers 422 with type invalid-password at body.currentPassword. A
missing one answers the same, or validation-error where the field is
required. Ask for the password and send the request again.`

// passwordProof is a body carrying the account's current password.
type passwordProof struct {
	CurrentPassword httpapi.SecretText `json:"currentPassword" writeOnly:"true" maxLength:"128" doc:"The account's current password."`
}

// PasswordProof names passwordProof for embedding, as OutgoingMessageSummary
// does in mailapi, whose NOTE says why.
type PasswordProof = passwordProof

// passwordProofInput is a body that carries the account's current password,
// with the client address the password check counts attempts by.
type passwordProofInput[Body any] struct {
	addr netip.Addr
	Body Body
}

// Resolve fills the client address for throttling.
func (in *passwordProofInput[Body]) Resolve(ctx huma.Context) []error {
	return httpapi.ClientAddr(ctx, &in.addr)
}

// passwordProofResponses adds the password check's failures to responses,
// beside any 422 examples they already hold. The caller describes the 422, whose
// other refusals it knows.
func passwordProofResponses(responses map[string]*huma.Response) {
	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	content := invalid.Content[httpapi.ProblemContentType]
	if content.Examples == nil {
		content.Examples = map[string]*huma.Example{}
	}
	content.Examples["invalidPassword"] = &huma.Example{Value: passwordProblem(account.ErrInvalidCredentials)}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent wrong passwords for this account from this address."
	throttled.Content[httpapi.ProblemContentType].Example = throttleProblem(session.ErrThrottled)
}

// verifyPasswordProof checks password, sent from addr, as the current
// password of the caller's account. It returns a failure as
// [passwordProblem] maps it, an unexpected one unchanged. An operation that
// asks for the password calls it before its service, which trusts that it did;
// "Decisions across features" in the area's README says which ones ask.
func verifyPasswordProof(ctx context.Context, sessions *session.Service, password sensitive.Text, addr netip.Addr) error {
	// No account's password is empty, so an empty one is refused before it is
	// hashed or counted.
	if password.IsZero() {
		return passwordProblem(account.ErrInvalidCredentials)
	}
	if err := sessions.VerifyPassword(ctx, currentFrom(ctx).Identity.User, password, addr); err != nil {
		return passwordProblem(err)
	}
	return nil
}

// passwordProblem maps the password check's failures, or returns err
// unchanged.
func passwordProblem(err error) error {
	if errors.Is(err, account.ErrInvalidCredentials) {
		return httpapi.NewProblem(http.StatusUnprocessableEntity, invalidPasswordType, "Incorrect password", invalidPasswordMessage,
			httpapi.InputError{Location: "body.currentPassword", Message: invalidPasswordMessage})
	}
	return throttleProblem(err)
}
