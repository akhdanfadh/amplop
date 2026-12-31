// Package identityapi registers identity's HTTP operations on the kit:
// setup, sessions, two-factor authentication, email verification, password
// reset, registration, members, maintenance, the system email, and the notice
// after a restore.
package identityapi

import (
	"encoding/json"
	"fmt"
	"time"

	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/members"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/restorenotice"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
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
	tagMaintenance       = "Maintenance"
	tagSystemEmail       = "System Email"
	tagRestoreNotice     = "Restore Notice"
)

// Checker returns identity's access check, which the kit asks about every
// operation that needs a session, on sessions.
func Checker(sessions *session.Service) httpapi.Checker {
	return sessionChecker{service: sessions}
}

// Register adds identity's operations, tags, refusal, and, in the API
// overview, its example and the paragraph on the password to api. Each
// feature's operations call its service, and registering calls none of them;
// now is the clock identity counts cookie lifetimes by, the one the services
// count by.
func Register(api *httpapi.API, setups *setup.Service, sessions *session.Service, twoFactor *totp.Service,
	systemMail *systememail.Service, verification *emailverification.Service, memberService *members.Service,
	maintenanceService *maintenance.Service, registrations *registration.Service, passwordResets *passwordreset.Service,
	restoreNotices *restorenotice.Service, now func() time.Time) {
	addTags(api)
	addAccessRefusals(api)
	api.DescribeInputExample(inputExample())
	api.DescribeWrites(passwordProofOverview)

	registerSetup(api, setups, now)
	registerSession(api, sessions, restoreNotices, now)
	registerTOTP(api, sessions, twoFactor, now)
	registerSystemEmail(api, sessions, systemMail)
	registerEmailVerification(api, verification)
	registerMembers(api, sessions, memberService)
	registerMaintenance(api, sessions, maintenanceService)
	registerRegistration(api, sessions, registrations)
	registerPasswordReset(api, passwordResets)
	registerRestoreNotice(api, restoreNotices)
}

// addTags adds identity's tags, each with what its operations do, in the
// order the OpenAPI document lists them.
func addTags(api *httpapi.API) {
	api.AddTag(tagSetup, "Create the first administrator of a new instance.")
	api.AddTag(tagSessions, "Sign in and out, and see or end the signed-in account's sessions.")
	api.AddTag(tagTwoFactor, "Enroll an authenticator, replace backup codes, turn two-factor authentication off, or stop the offer to set it up.")
	api.AddTag(tagEmailVerification, "Verify the signed-in account's email address with an emailed link. A link is sent only when the account asks.")
	api.AddTag(tagPasswordReset, "Set a forgotten password with an emailed link.")
	api.AddTag(tagRegistration, "Open or close registration, and create member accounts with emailed links.")
	api.AddTag(tagMembers, "List, deactivate, and reactivate accounts. Administrators only.")
	api.AddTag(tagMaintenance, "See whether amplop is under maintenance, and start or end it. "+
		"While amplop is under maintenance, Sign In answers a member 403 with type under-maintenance. "+
		"A member's session from before can only call Get Current Session and Sign Out. "+
		"Every other operation that needs a session answers it 403 with type session-on-hold, but for one tagged Redirects, which redirects.")
	api.AddTag(tagSystemEmail, "The instance's own sender of links and notices. Administrators only.")
	api.AddTag(tagRestoreNotice, "The notice that the database was restored from a backup, which Get Current Session shows, and the emails about it, which administrators can list and send.")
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
