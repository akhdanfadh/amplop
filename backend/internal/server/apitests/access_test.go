package apitests

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// The server refuses a caller on every operation whose contract lists the
// refusal: no session with 401 unauthenticated, the member on an
// administrator's operation with 403 forbidden, and an administrator
// without two-factor authentication with 403 totp-required. A request
// carries no input, so each refusal comes before the server reads any.
//
// DESIGN: an operation's access level writes both the refusals its
// contract lists and the check, so a wrong level moves both and this test
// still passes. Each feature's own tests hold who may call its operations.
func TestAccess(t *testing.T) {
	t.Parallel()

	// Given the member, and an administrator without two-factor
	// authentication on a deployment of their own.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	_, setupAPI, admin := adminWithoutTOTP(t)
	spec := servertest.Spec(t)
	scheme := spec.Components.SecuritySchemes["sessionCookie"]
	require.NotNil(t, scheme, "the contract names no sessionCookie scheme")
	sessionCookie := scheme.Value.Name
	callers := []struct {
		name   string
		api    *servertest.Copy
		client *http.Client
		status int
		typ    string
	}{
		{
			name: "no session", api: api, client: servertest.NewClient(t),
			status: http.StatusUnauthorized, typ: "unauthenticated",
		},
		{
			name: "a member on an administrator's operation", api: api, client: deployment.Member(t),
			status: http.StatusForbidden, typ: "forbidden",
		},
		{
			name: "an administrator without two-factor authentication", api: setupAPI, client: admin,
			status: http.StatusForbidden, typ: "totp-required",
		},
	}

	for _, c := range callers {
		t.Run(c.name, func(t *testing.T) {
			typ := "/api/v0/problems/" + c.typ
			listed := 0
			for _, path := range slices.Sorted(maps.Keys(spec.Paths.Map())) {
				operations := spec.Paths.Value(path).Operations()
				for _, method := range slices.Sorted(maps.Keys(operations)) {
					if !slices.Contains(servertest.ProblemTypes(operations[method], c.status), typ) {
						continue
					}
					listed++
					request := emptyRequest(t, c.api, method, spec.Servers[0].URL+path)

					t.Run(operations[method].OperationID, func(t *testing.T) {
						resp, err := c.client.Do(request)
						require.NoError(t, err)
						body, err := io.ReadAll(resp.Body)
						require.NoError(t, err)
						require.NoError(t, resp.Body.Close())

						// Then the server refuses it, and clears the session
						// cookie only when no session is left.
						require.Equal(t, c.status, resp.StatusCode, "%s %s answered: %s", method, path, body)
						var problem struct{ Type string }
						require.NoError(t, json.Unmarshal(body, &problem))
						assert.Equal(t, typ, problem.Type)
						if c.status != http.StatusUnauthorized {
							assert.Empty(t, resp.Cookies())
							return
						}
						require.Len(t, resp.Cookies(), 1)
						assert.Equal(t, sessionCookie, resp.Cookies()[0].Name)
						assert.Negative(t, resp.Cookies()[0].MaxAge)
					})
				}
			}
			assert.NotZero(t, listed, "the contract lists %s on no operation: the test reads it wrongly", c.typ)
		})
	}
}

// emptyRequest returns a request to api for the operation with method at
// path, a path of the contract, with no body and no query, 1 for each
// path parameter, and no Sec-Fetch-Dest.
func emptyRequest(t *testing.T, api *servertest.Copy, method, path string) *http.Request {
	t.Helper()
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		// The server refuses a caller before it reads a parameter, so any
		// value stands for one.
		if strings.HasPrefix(segment, "{") {
			segments[i] = "1"
		}
	}
	request, err := http.NewRequestWithContext(t.Context(), method, api.URL.String()+strings.Join(segments, "/"), nil)
	require.NoError(t, err)
	// A client that is no browser sends no Sec-Fetch-Dest, and every
	// operation answers it; a browser's fetch() is refused by the one that
	// answers only a frame, before the access check. The kit's client sends
	// none for a header set to "".
	request.Header.Set("Sec-Fetch-Dest", "")
	return request
}

// The credentials of the administrator [adminWithoutTOTP] sets up.
const (
	firstAdminEmail    = "root@example.com"
	firstAdminPassword = "correct horse battery staple"
)

// adminWithoutTOTP returns a client signed in as the first administrator,
// just set up and so without two-factor authentication, and the
// deployment and copy it was set up on, which are the test's own. The
// copy's requests get [enrollmentTime], so two-factor can be set up on it.
func adminWithoutTOTP(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
	t.Helper()
	token := "a-setup-token-of-at-least-32-characters"
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	api := deployment.StartCopy(t, servertest.CopyOptions{
		Settings:       map[string]string{"AMPLOP_SETUP_TOKEN": token},
		RequestTimeout: enrollmentTime,
	})
	client := servertest.NewClient(t)
	resp := post(t, client, api.URL.JoinPath("/api/v0/setup").String(),
		`{"token":"`+token+`","email":"`+firstAdminEmail+`","password":"`+firstAdminPassword+`"}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	return deployment, api, client
}
