package identitystore

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/registration"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// registeredEmail is the address a visitor registers in these tests.
const registeredEmail = "visitor@example.org"

// register completes a registration link to email with [deactivatedPassword]
// and returns the new member.
func register(t *testing.T, f deactivatedAccounts, email string) account.User {
	t.Helper()

	secret, _ := saveRegistrationLink(t, f.conn, email)
	completion := registration.NewCompletion(f.db, func() time.Time { return requestNow })
	user, err := completion.Complete(t.Context(), registration.CompleteInput{Secret: sensitive.NewText(secret), Email: email, Password: sensitive.NewText(deactivatedPassword)})
	require.NoError(t, err)
	return user
}

// A registered member is a member like any other: listed, deactivated, told
// so at sign-in, and reactivated, and the three events stay apart.
func TestRegisteredMemberDeactivation(t *testing.T) {
	// Given an administrator with admin access and a member who registered.
	f := newDeactivatedAccounts(t, false)
	admin, send := deactivatedAPI(t, f)
	openRegistration(t, f.conn)
	registered := register(t, f, registeredEmail)
	path := "/members/" + strconv.FormatInt(registered.ID.Int64(), 10)
	signIn := `{"email":"` + registeredEmail + `","password":"` + deactivatedPassword + `"}`

	// When the administrator lists members and deactivates the registrant,
	// who signs in, then reactivates them, who signs in again.
	listed := send(http.MethodGet, "/members", "", admin)
	deactivated := send(http.MethodPost, path+"/deactivate", "", admin)
	refused := send(http.MethodPost, "/sessions", signIn, nil)
	reactivated := send(http.MethodPost, path+"/reactivate", "", admin)
	signedIn := send(http.MethodPost, "/sessions", signIn, nil)

	// Then the list shows a verified member, the deactivated sign-in learns
	// why, and the reactivated one succeeds.
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	var body struct {
		Data struct {
			Members []struct {
				ID            int64  `json:"id"`
				Role          string `json:"role"`
				EmailVerified bool   `json:"emailVerified"`
			} `json:"members"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &body))
	require.Len(t, body.Data.Members, 3)
	assert.Equal(t, registered.ID.Int64(), body.Data.Members[2].ID)
	assert.Equal(t, "member", body.Data.Members[2].Role)
	assert.True(t, body.Data.Members[2].EmailVerified)
	require.Equal(t, http.StatusOK, deactivated.Code, deactivated.Body.String())
	assert.Equal(t, http.StatusForbidden, refused.Code, refused.Body.String())
	assert.Contains(t, refused.Body.String(), `"type":"/api/v0/problems/account-deactivated"`)
	require.Equal(t, http.StatusOK, reactivated.Code, reactivated.Body.String())
	assert.Equal(t, http.StatusCreated, signedIn.Code, signedIn.Body.String())
	assert.Equal(t, []auditEvent{
		{Action: "member-registered", Target: new(registered.ID.Int64())},
		memberEvent("member-deactivated", f.admin, registered.ID.Int64()),
		memberEvent("member-reactivated", f.admin, registered.ID.Int64()),
	}, auditEvents(t, f.conn))
}

// A deactivated account still has its address, so asking to register it
// emails the notice, as for any account; the answer must not depend on the
// account's state.
func TestRegistrationRequestDeactivated(t *testing.T) {
	f := newDeactivatedAccounts(t, false)
	openRegistration(t, f.conn)
	_, err := f.members.Deactivate(t.Context(), memberid.From(f.admin), memberid.From(f.member))
	require.NoError(t, err)
	mailer := &verificationMailer{}
	requests := registration.NewRequests(f.db, mailer, &url.URL{Scheme: "https", Host: "mail.example.com"}, func() time.Time { return requestNow }, discard)

	require.NoError(t, requests.Send(t.Context(), "member@example.com", netip.MustParseAddr("192.0.2.1")))

	assert.Len(t, mailer.bodies, 1)
	assert.Empty(t, registrationLinkHashes(t, f.conn))
	var outcome string
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT outcome FROM registration_attempts").Scan(&outcome))
	assert.Equal(t, "notice", outcome)
}
