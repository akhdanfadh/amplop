package apitests

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// passwordProofRow says, for one operation, whether it asks for the
// account's password, as `currentPassword` in its body.
type passwordProofRow struct {
	// asks is a valid body without the password; nil for an operation that
	// asks nothing, which says why in reason.
	asks   map[string]any
	reason string
	// given brings the deployment to the state in which an operation whose
	// password is optional asks for it; bodyDecides says that asks alone
	// makes it ask, in any state. Such a row has one of the two.
	given       func(t *testing.T, deployment *servertest.Deployment)
	bodyDecides bool
	// target returns the ID sent in place of the path's {id}, of one the
	// operation takes, so that the password alone is wrong. A path with an
	// ID needs it.
	target func(t *testing.T, deployment *servertest.Deployment) int64
}

// passwordProofRows has a row for every write on the administrator's group,
// and for every operation that takes `currentPassword`, by operation ID.
var passwordProofRows = map[string]passwordProofRow{
	"deactivateMember":           {asks: map[string]any{}, target: templateMember},
	"reactivateMember":           {asks: map[string]any{}, target: templateMember},
	"saveMaintenance":            {asks: map[string]any{"underMaintenance": false}, given: startMaintenance},
	"saveRegistrationSettings":   {asks: map[string]any{"open": true}, bodyDecides: true},
	"saveSystemEmail":            {asks: noMailServer()},
	"sendSystemEmailTestMessage": {reason: "a passed test ends a pause of registration, which an administrator opened"},
	"showWaitingTOTPBackupCodes": {asks: map[string]any{}},
	"startTOTPEnrollment":        {asks: map[string]any{}},
}

// templateMember returns the ID of the deployment's member.
func templateMember(t *testing.T, deployment *servertest.Deployment) int64 {
	t.Helper()
	return memberID(t, deployment, servertest.MemberEmail)
}

// Every administrator's operation that writes says whether it asks for the
// account's password, and each operation that asks refuses a wrong one, at
// its field, and counts it as a wrong sign-in
// (internal/identity/README.md, "Decisions across features"). Each takes a
// password of the same length, and the description of its 422 mentions it.
//
// DESIGN: an operation outside the administrator's group that lets someone
// in, or takes away someone else's access, and takes no password is not seen
// here.
func TestPasswordProof(t *testing.T) {
	t.Parallel()
	spec := servertest.Spec(t)
	longest := spec.Components.Schemas["PasswordProof"].Value.Properties["currentPassword"].Value.MaxLength
	require.NotNil(t, longest)

	listed := map[string]bool{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			field, required := currentPasswordOf(op)
			takes := field != nil
			// As in [TestAccess], the refusal tells the administrator's group.
			adminWrites := method != http.MethodGet &&
				slices.Contains(servertest.ProblemTypes(op, http.StatusForbidden), "/api/v0/problems/forbidden")
			row, ok := passwordProofRows[op.OperationID]
			listed[op.OperationID] = ok
			if !ok {
				assert.False(t, takes || adminWrites, "%s has no row in passwordProofRows: decide whether it asks for the password, "+
					`by internal/identity/README.md, "Decisions across features"`, op.OperationID)
				continue
			}
			if row.asks == nil {
				assert.NotEmpty(t, row.reason, "%s asks for no password and says no reason", op.OperationID)
				assert.False(t, takes, "%s takes currentPassword, and its row says that it asks nothing", op.OperationID)
				continue
			}
			if !assert.True(t, takes, "%s asks for the password and takes no currentPassword", op.OperationID) {
				continue
			}
			assert.Contains(t, description422(op), "password",
				"%s asks for the password, and the description of its 422 doesn't mention it", op.OperationID)
			assert.Equal(t, longest, field.MaxLength, "%s takes another length of currentPassword than PasswordProof", op.OperationID)
			if strings.Contains(path, "{") && !assert.NotNil(t, row.target,
				"%s has an ID in its path: say in target which one to send", op.OperationID) {
				continue
			}
			if !required && !assert.True(t, row.given != nil || row.bodyDecides,
				"%s takes currentPassword as optional: say in given or bodyDecides when it asks", op.OperationID) {
				continue
			}

			t.Run(op.OperationID, func(t *testing.T) {
				t.Parallel()
				// Given a deployment of its own, since the wrong passwords of
				// several rows would use up the limit, where the operation asks.
				deployment := servertest.NewDeployment(t, servertest.Options{})
				api := deployment.StartCopy(t, servertest.CopyOptions{})
				admin := deployment.Admin(t)
				if row.given != nil {
					row.given(t, deployment)
				}
				target := api.URL.String() + spec.Servers[0].URL + path
				if row.target != nil {
					target = strings.Replace(target, "{id}", strconv.FormatInt(row.target(t, deployment), 10), 1)
				}
				send := func(body map[string]any) awayAnswer {
					payload, err := json.Marshal(body)
					require.NoError(t, err)
					return answerOf(t, admin, jsonRequest(t, method, target, string(payload)))
				}

				// When the password is left out, where the contract lets it be.
				if !required {
					// Then it is refused, and nothing is counted.
					assertProblem(t, wrongPasswordProblem, send(row.asks))
					assert.Empty(t, signInFailures(t, deployment))
				}

				// When it is wrong.
				body := maps.Clone(row.asks)
				body["currentPassword"] = "a wrong password"
				got := send(body)

				// Then it is refused, and counted once.
				assertProblem(t, wrongPasswordProblem, got)
				assert.Equal(t, []signInFailure{{servertest.AdminEmail, visitorClient}}, signInFailures(t, deployment))
			})
		}
	}
	for id := range passwordProofRows {
		assert.True(t, listed[id], "%s is no operation of the contract", id)
	}
}

// description422 returns what the contract says of op's 422, empty where it
// has none.
func description422(op *openapi3.Operation) string {
	response := op.Responses.Status(http.StatusUnprocessableEntity)
	if response == nil || response.Value.Description == nil {
		return ""
	}
	return *response.Value.Description
}

// currentPasswordOf returns the `currentPassword` of op's body, nil where it
// has none, and whether the contract requires it.
func currentPasswordOf(op *openapi3.Operation) (field *openapi3.Schema, required bool) {
	if op.RequestBody == nil {
		return nil, false
	}
	media := op.RequestBody.Value.Content.Get("application/json")
	if media == nil {
		return nil, false
	}
	property := media.Schema.Value.Properties["currentPassword"]
	if property == nil {
		return nil, false
	}
	return property.Value, slices.Contains(media.Schema.Value.Required, "currentPassword")
}
