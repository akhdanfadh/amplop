// Package identityapi registers identity's HTTP operations on the kit:
// setup, sessions, two-factor authentication, email verification, password
// reset, registration, members and the system email.
package identityapi

import (
	"encoding/json"
	"fmt"
	"time"

	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/members"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
)

// Each of identity's operations lists one of these tags, which the API
// reference groups it under.
const (
	tagSetup             = "Setup"
	tagSessions          = "Sessions"
	tagTwoFactor         = "Two-Factor Authentication"
	tagEmailVerification = "Email Verification"
	tagPasswordReset     = "Password Reset"
	tagRegistration      = "Registration"
	tagMembers           = "Members"
	tagSystemEmail       = "System Email"
)

// Checker returns identity's access check, which the kit asks about every
// operation that needs a session, on sessions.
func Checker(sessions *session.Service) httpapi.Checker {
	return sessionChecker{service: sessions}
}

// Register adds identity's operations, tags, refusals and parts of the API
// overview to api. Each feature's operations call its service, and
// registering calls none of them; now is the clock identity counts cookie
// lifetimes by, the one the services count by.
func Register(api *httpapi.API, setups *setup.Service, sessions *session.Service, twoFactor *totp.Service,
	systemMail *systememail.Service, verification *emailverification.Service, memberService *members.Service,
	registrations *registration.Service, passwordResets *passwordreset.Service, now func() time.Time) {
	addTags(api)
	addAccessRefusals(api)
	api.DescribeAccess(accessOverview())
	api.DescribeInputExample(inputExample())

	registerSetup(api, setups, now)
	registerSession(api, sessions, now)
	registerTOTP(api, sessions, twoFactor, now)
	registerSystemEmail(api, systemMail)
	registerEmailVerification(api, verification)
	registerMembers(api, memberService)
	registerRegistration(api, registrations)
	registerPasswordReset(api, passwordResets)
}

// addTags adds identity's tags, each with what its operations do, in the
// order the OpenAPI document lists them.
func addTags(api *httpapi.API) {
	api.AddTag(tagSetup, "Create the first administrator of a new instance.")
	api.AddTag(tagSessions, "Sign in and out, and see or end the signed-in account's sessions.")
	api.AddTag(tagTwoFactor, "Enroll an authenticator, replace backup codes, or turn two-factor authentication off.")
	api.AddTag(tagEmailVerification, "Verify the signed-in account's email address with an emailed link. A link is sent only when the account asks.")
	api.AddTag(tagPasswordReset, "Set a forgotten password with an emailed link.")
	api.AddTag(tagRegistration, "Open or close registration, and create member accounts with emailed links.")
	api.AddTag(tagMembers, "List, deactivate, and reactivate accounts. Administrators only.")
	api.AddTag(tagSystemEmail, "The instance's own sender of links and notices. Administrators only.")
}

// accessOverview returns the API overview's paragraph on who may call what.
func accessOverview() string {
	return `An administrator without two-factor authentication gets a session that lasts
` + duration.Words(session.EnrollmentSessionLifetime) + ` and can only set it up: Get Current Session, Sign Out, Get
Two-Factor Status, Start Two-Factor Enrollment, Check Two-Factor Enrollment
Code, Show Waiting Backup Codes, Finish Two-Factor Enrollment, and Cancel
Two-Factor Enrollment. Every other operation that needs a session answers 403
with type totp-required.`
}

// inputExample returns the API overview's example of input errors: setup's
// answer to a short password, built from the problem it answers with.
func inputExample() string {
	problem := invalidPasswordProblem("body.password")
	input := problem.Errors[0]
	return fmt.Sprintf(`For example, a 422 response from POST %s:

~~~json
{
  "type": %s,
  "status": %d,
  "title": %s,
  "detail": %s,
  "errors": [
    {"location": %s, "message": %s}
  ]
}
~~~`, setupPath, jsonString(problem.Type), problem.Status, jsonString(problem.Title), jsonString(problem.Detail),
		jsonString(input.Location), jsonString(input.Message))
}

// jsonString returns text as a JSON string.
func jsonString(text string) string {
	// A string always encodes, so the error is nil.
	encoded, _ := json.Marshal(text)
	return string(encoded)
}
