package identityapi

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/infra/httpapi"
)

// A link given with another email marks the email field, says what to type,
// and names no address.
func TestLinkEmailMismatchProblem(t *testing.T) {
	problem := linkEmailMismatchProblem()

	assert.Equal(t, http.StatusUnprocessableEntity, problem.Status)
	assert.Equal(t, []httpapi.InputError{{Location: "body.email", Message: "Enter the email address this link was sent to."}}, problem.Errors)
}
