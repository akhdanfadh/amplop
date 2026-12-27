package apitests

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/gmail/v1"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
)

// labelsAPIPath is the label operations' path under api's address.
const labelsAPIPath = "/api/v0/labels"

// labelAnswer is what a test reads of a label in an answer.
type labelAnswer struct {
	ID        uuid.UUID
	AccountID int64 `json:"accountId"`
	Name      string
	Parent    *uuid.UUID
}

// changeLabel sends body to path with method, as member through api, and
// returns the answer's status and body.
func changeLabel(t testing.TB, api *servertest.Copy, member *http.Client, method, path, body string) (int, []byte) {
	t.Helper()
	return sendJSON(t, member, method, api.URL.JoinPath(path).String(), body)
}

// createLabel makes a label name under parent, at the top when nil, in
// account as member through api, requires a 201, and returns it.
func createLabel(t testing.TB, api *servertest.Copy, member *http.Client, account int64, name string, parent *uuid.UUID) labelAnswer {
	t.Helper()
	body, err := json.Marshal(map[string]any{"accountId": account, "name": name, "parent": parent})
	require.NoError(t, err)
	status, raw := changeLabel(t, api, member, http.MethodPost, labelsAPIPath, string(body))
	require.Equal(t, http.StatusCreated, status, string(raw))
	var created struct{ Data labelAnswer }
	require.NoError(t, json.Unmarshal(raw, &created))
	return created.Data
}

// placeNames returns the name of each of member's labels, by place, as
// List Places gives them through api.
func placeNames(t testing.TB, api *servertest.Copy, member *http.Client) map[uuid.UUID]labelAnswer {
	t.Helper()
	var list struct {
		Data struct {
			Places []struct {
				AccountID int64 `json:"accountId"`
				Place     string
				Name      *string
				Parent    *uuid.UUID
			}
		}
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/places").String(), http.StatusOK, &list)
	labels := map[uuid.UUID]labelAnswer{}
	for _, place := range list.Data.Places {
		if place.Name == nil {
			continue
		}
		id := uuid.MustParse(place.Place)
		labels[id] = labelAnswer{ID: id, AccountID: place.AccountID, Name: *place.Name, Parent: place.Parent}
	}
	return labels
}

// labelSeed is two Google accounts: alex's with a label whose name is taken
// for the tests, one whose long name leaves little room under it, and a
// message; blair's with a label.
func labelSeed() googleemulator.Seed {
	const alex, blair = "alex@example.com", "blair@example.com"
	return googleemulator.Seed{
		Users:   []googleemulator.User{{Email: alex, Name: "Alex"}, {Email: blair, Name: "Blair"}},
		Clients: []googleemulator.Client{mailApp},
		Labels: []googleemulator.Label{
			{ID: "Label_1", Mailbox: alex, Name: "Taken"},
			{ID: "Label_2", Mailbox: alex, Name: strings.Repeat("L", 200)},
			{ID: "Label_3", Mailbox: blair, Name: "Home"},
		},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: blair, Subject: "Hello"},
			{ID: "m2", Mailbox: blair, From: alex, Subject: "Hello"},
		},
	}
}

// A member makes, renames, moves, and deletes labels at Gmail, and amplop
// shows the labels as Gmail lists them after. The subtests run in order on
// one deployment, with two accounts; each works on labels of its own,
// refused stops blair's account, and the last stops alex's.
func TestLabels(t *testing.T) {
	t.Parallel()
	seed := labelSeed()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	connect := connectedAccountsPath + "/google"
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "alex@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "blair@example.com"))
	deployment.WaitForJobs(t)
	accounts := listAccounts(t, api, member)
	require.Len(t, accounts, 2)
	alexAccount, blairAccount := accounts[0].ID, accounts[1].ID
	alexMail := gmailAs(t, deployment, "alex@example.com")

	// Create, edit, and delete answer with the labels as Gmail saved them,
	// which List Places shows; the labels inside one follow it. The
	// account's sync state is kept.
	t.Run("changes", func(t *testing.T) {
		// A write that set the sync state's time would show.
		deployment.Clock.Advance(time.Minute)
		before := syncReports(t, api, member)

		receipts := createLabel(t, api, member, alexAccount, "Receipts", nil)
		year := createLabel(t, api, member, alexAccount, "2026", &receipts.ID)
		archive := createLabel(t, api, member, alexAccount, "Archive", nil)
		status, raw := changeLabel(t, api, member, http.MethodPatch, labelsAPIPath+"/"+receipts.ID.String(),
			`{"name":"Bills","parent":"`+archive.ID.String()+`"}`)
		var edited struct{ Data labelAnswer }
		require.NoError(t, json.Unmarshal(raw, &edited))
		afterEdit := placeNames(t, api, member)
		gmailAfterEdit, err := alexMail.Users.Labels.List("me").Do()
		require.NoError(t, err)
		deleteStatus, deleteRaw := changeLabel(t, api, member, http.MethodDelete, labelsAPIPath+"/"+archive.ID.String(), "")
		var deleted struct{ Data struct{ Deleted []uuid.UUID } }
		require.NoError(t, json.Unmarshal(deleteRaw, &deleted))
		afterDelete := placeNames(t, api, member)

		assert.Equal(t, labelAnswer{ID: receipts.ID, AccountID: alexAccount, Name: "Receipts"}, receipts)
		assert.Equal(t, &receipts.ID, year.Parent)
		require.Equal(t, http.StatusOK, status, string(raw))
		assert.Equal(t, labelAnswer{ID: receipts.ID, AccountID: alexAccount, Name: "Bills", Parent: &archive.ID}, edited.Data)
		assert.Equal(t, edited.Data, afterEdit[receipts.ID])
		assert.Equal(t, &receipts.ID, afterEdit[year.ID].Parent)
		var gmailNames []string
		for _, l := range gmailAfterEdit.Labels {
			gmailNames = append(gmailNames, l.Name)
		}
		assert.Contains(t, gmailNames, "Archive/Bills/2026")
		require.Equal(t, http.StatusOK, deleteStatus, string(deleteRaw))
		assert.ElementsMatch(t, []uuid.UUID{archive.ID, receipts.ID, year.ID}, deleted.Data.Deleted)
		for _, id := range deleted.Data.Deleted {
			assert.NotContains(t, afterDelete, id)
		}
		assert.Equal(t, before, syncReports(t, api, member))
	})

	// A refusal names its field or what is not found, and changes nothing.
	t.Run("refused", func(t *testing.T) {
		long := uuid.MustParse(labelPlace(t, api, member, strings.Repeat("L", 200)))
		home := labelPlace(t, api, member, "Home")
		create := func(name, parent string) string {
			return `{"accountId":` + strconv.FormatInt(alexAccount, 10) + `,"name":"` + name + `","parent":` + parent + `}`
		}
		before := placeNames(t, api, member)
		// A client shows these texts, spelled out as it reads them.
		const parentMessage = "Choose one of this account's labels, not this one or one inside it."

		for _, c := range []struct {
			name, method, path, body   string
			status                     int
			problem, location, message string
		}{
			{"a separator", http.MethodPost, labelsAPIPath, create("A/B", "null"), http.StatusUnprocessableEntity, "validation-error", "body.name", `Can't contain "/".`},
			{"a name taken", http.MethodPost, labelsAPIPath, create("taken", "null"), http.StatusUnprocessableEntity, "validation-error", "body.name", "This account already has a label with this name."},
			{"a name Gmail keeps", http.MethodPost, labelsAPIPath, create("inbox", "null"), http.StatusUnprocessableEntity, "validation-error", "body.name", "Gmail keeps this name for its own labels."},
			{"too long under its parent", http.MethodPost, labelsAPIPath, create(strings.Repeat("x", 30), `"`+long.String()+`"`), http.StatusUnprocessableEntity, "validation-error", "body.name", "Too long with the names of the labels it's under."},
			// White space the schema's pattern does not know, U+00A0.
			{"blank", http.MethodPost, labelsAPIPath, create("\u00a0", "null"), http.StatusUnprocessableEntity, "validation-error", "body.name", "Enter a valid value."},
			{"no such parent", http.MethodPost, labelsAPIPath, create("New", `"`+uuid.New().String()+`"`), http.StatusUnprocessableEntity, "validation-error", "body.parent", parentMessage},
			{"another account's parent", http.MethodPost, labelsAPIPath, create("New", `"`+home+`"`), http.StatusUnprocessableEntity, "validation-error", "body.parent", parentMessage},
			{"itself as its parent", http.MethodPatch, labelsAPIPath + "/" + long.String(), `{"name":"L","parent":"` + long.String() + `"}`, http.StatusUnprocessableEntity, "validation-error", "body.parent", parentMessage},
			{"no such label to edit", http.MethodPatch, labelsAPIPath + "/" + uuid.New().String(), `{"name":"New","parent":null}`, http.StatusNotFound, "label-not-found", "", ""},
			{"no such label to delete", http.MethodDelete, labelsAPIPath + "/" + uuid.New().String(), "", http.StatusNotFound, "label-not-found", "", ""},
			{"no such account", http.MethodPost, labelsAPIPath, `{"accountId":` + strconv.FormatInt(blairAccount+1000, 10) + `,"name":"New","parent":null}`, http.StatusNotFound, "connected-account-not-found", "", ""},
		} {
			t.Run(c.name, func(t *testing.T) {
				status, raw := changeLabel(t, api, member, c.method, c.path, c.body)

				require.Equal(t, c.status, status, string(raw))
				problem, location := problemOf(t, raw)
				assert.Equal(t, "/api/v0/problems/"+c.problem, problem)
				assert.Equal(t, c.location, location)
				assert.Equal(t, c.message, inputMessageOf(t, raw))
			})
		}
		assert.Equal(t, before, placeNames(t, api, member))

		inBlair := `{"accountId":` + strconv.FormatInt(blairAccount, 10) + `,"name":"New","parent":null}`

		// When recording that Google refused the account outlasts the budget,
		// the wait was amplop's own: the member is told that the server is
		// busy, not the provider, and the log names the step.
		t.Run("access removal not recorded in time", func(t *testing.T) {
			// Given blair's access removed at Google, a copy with the times
			// of "busy", which has kept no access token, and blair's account
			// locked, so amplop can't record the refusal.
			short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
			deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, blairAccount))
			holder := takeLocks(t, deployment, "SELECT 1 FROM connected_accounts WHERE id = $1 FOR UPDATE", blairAccount)

			// When the member makes a label, and the record waits past the
			// budget.
			answered := sendAway(member, jsonRequest(t, http.MethodPost, short.URL.JoinPath(labelsAPIPath).String(), inBlair))
			postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the refusal did not wait for the account")
			got := <-answered
			releaseGivenUp(t, deployment, holder)

			// Then the server is busy, and the log says in which step.
			require.NoError(t, got.err)
			require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
			problem, _ := problemOf(t, got.body)
			assert.Equal(t, "/api/v0/problems/service-busy", problem)
			assert.Contains(t, loggedCause(t, short.Logs(), "service-busy"), "provider budget ran out in a step of amplop's own: mark connected account needs reconnect: ")
		})

		// Access the member removed at Google shows as Gmail refusing the
		// access token amplop still holds, and the request that meets it
		// says the account needs reconnecting.
		t.Run("access removed", func(t *testing.T) {
			deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, blairAccount))
			asked := deployment.Gmail.Requests(http.MethodGet, labelsPath)

			status, raw := changeLabel(t, api, member, http.MethodPost, labelsAPIPath, inBlair)

			require.Equal(t, http.StatusConflict, status, string(raw))
			problem, _ := problemOf(t, raw)
			assert.Equal(t, "/api/v0/problems/account-needs-reconnect", problem)
			assert.Greater(t, deployment.Gmail.Requests(http.MethodGet, labelsPath), asked, "Gmail refused the token")
			assert.NotContains(t, api.Logs(), "label change not saved after failing", "only the member can act")
		})

		// An account known to need reconnecting is refused without asking
		// Gmail.
		t.Run("needs reconnect", func(t *testing.T) {
			asked := deployment.Gmail.Requests(http.MethodGet, labelsPath)

			status, raw := changeLabel(t, api, member, http.MethodPost, labelsAPIPath, inBlair)

			require.Equal(t, http.StatusConflict, status, string(raw))
			problem, _ := problemOf(t, raw)
			assert.Equal(t, "/api/v0/problems/account-needs-reconnect", problem)
			assert.Equal(t, asked, deployment.Gmail.Requests(http.MethodGet, labelsPath))
		})

		// The same slow record, met only after a reconnect changed the
		// credential the request had read: the wait is amplop's own there
		// too. The test leaves blair's access removed at Google.
		t.Run("access removal after a reconnect not recorded in time", func(t *testing.T) {
			// Given a label asked of a copy with the times of "busy", which
			// has kept no access token, with Google's answer to its refresh
			// held. While it is held, the member reconnects the account, so
			// the request finds its credential changed and tries the new
			// one, and removes amplop's access, so Google refuses that one.
			// Done before, the request would meet both at its first try.
			// The account is locked, so amplop can't record the refusal.
			short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
			require.Equal(t, "connected", connectAs(t, deployment, api, member, reconnectPath(blairAccount), "blair@example.com"))
			deployment.WaitForJobs(t)
			held := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)
			answered := sendAway(member, jsonRequest(t, http.MethodPost, short.URL.JoinPath(labelsAPIPath).String(), inBlair))
			held.Accepted(t)
			require.Equal(t, "connected", connectAs(t, deployment, api, member, reconnectPath(blairAccount), "blair@example.com"))
			// The reconnect's own sync would otherwise meet the refusal
			// first.
			deployment.WaitForJobs(t)
			deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, blairAccount))
			holder := takeLocks(t, deployment, "SELECT 1 FROM connected_accounts WHERE id = $1 FOR UPDATE", blairAccount)

			// When Google answers the first refresh, and the record waits
			// past the budget.
			held.Release(t)
			postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the refusal did not wait for the account")
			got := <-answered
			releaseGivenUp(t, deployment, holder)

			// Then the server is busy, and the log says in which step.
			require.NoError(t, got.err)
			require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
			problem, _ := problemOf(t, got.body)
			assert.Equal(t, "/api/v0/problems/service-busy", problem)
			assert.Contains(t, loggedCause(t, short.Logs(), "service-busy"), "provider budget ran out in a step of amplop's own: mark connected account needs reconnect: ")
		})
	})

	// Gmail slower than the budget is answered 503, and the labels are still
	// listed and saved after: a copy whose requests have 4 seconds keeps 3
	// for that, so Gmail has 1.
	t.Run("busy", func(t *testing.T) {
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		held := deployment.Gmail.Hold(t, http.MethodPost, labelsPath)

		status, raw := changeLabel(t, short, member, http.MethodPost, labelsAPIPath,
			`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"Slow","parent":null}`)
		held.Release(t)

		require.Equal(t, http.StatusServiceUnavailable, status, string(raw))
		problem, _ := problemOf(t, raw)
		assert.Equal(t, "/api/v0/problems/mail-provider-busy", problem)
		labelPlace(t, api, member, "Slow")
	})

	// Taking the access token stays within the budget too. Google's token
	// endpoint not answering reads as a busy provider either way, so only
	// the time tells: the answer comes while the request still has some.
	t.Run("access token slow", func(t *testing.T) {
		const requestTime = 4 * time.Second
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: requestTime})
		held := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)

		start := microtime.Now()
		status, raw := changeLabel(t, short, member, http.MethodPost, labelsAPIPath,
			`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"Untried","parent":null}`)
		took := time.Since(start)
		held.Release(t)

		require.Equal(t, http.StatusServiceUnavailable, status, string(raw))
		problem, _ := problemOf(t, raw)
		assert.Equal(t, "/api/v0/problems/mail-provider-busy", problem)
		assert.Less(t, took, requestTime)
	})

	// A member who reconnects the account while Google answers a refresh
	// has given amplop a new credential: the label is made with it, rather
	// than refused for the one it replaced.
	t.Run("reconnected during a refresh", func(t *testing.T) {
		// Given a new label asked of a copy that has kept no access token,
		// and Google's answer to its refresh held.
		fresh := deployment.StartCopy(t, servertest.CopyOptions{})
		held := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)
		answered := sendAway(member, jsonRequest(t, http.MethodPost, fresh.URL.JoinPath(labelsAPIPath).String(),
			`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"Reconnected","parent":null}`))
		held.Accepted(t)

		// When the member reconnects the account, and Google answers after
		// that.
		require.Equal(t, "connected", connectAs(t, deployment, api, member, reconnectPath(alexAccount), "alex@example.com"))
		held.Release(t)
		got := <-answered

		// Then the label is made.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusCreated, got.status, string(got.body))
		labelPlace(t, api, member, "Reconnected")

		// The reconnect's own sync ends before the next subtest holds a
		// call that it could make.
		deployment.WaitForJobs(t)
	})

	// An access token Gmail refuses once, with the account as it was, is
	// answered as a provider that is busy, and the log says what Gmail
	// answered.
	t.Run("access token refused once", func(t *testing.T) {
		before := len(api.Logs())
		// The connector lists the labels before it creates one.
		held := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
		request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(labelsAPIPath).String(),
			`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"Refused","parent":null}`)

		answered := sendAway(member, request)
		held.Answer(t, http.StatusUnauthorized)
		got := <-answered

		require.NoError(t, got.err)
		require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/mail-provider-busy", problem)
		assert.Contains(t, loggedCause(t, api.Logs()[before:], "mail-provider-busy"), "gmail api: 401")
	})

	// Asking for the account's state after a refused access token stays
	// within the budget too, which keeps the time for the list after: with
	// Google's token endpoint not answering, amplop still shows what Gmail
	// has.
	t.Run("account state slow after a refused token", func(t *testing.T) {
		// Given a new label whose first call is held at Gmail, asked of a
		// copy with the times of "busy", and another label made at Gmail
		// itself meanwhile.
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		held := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
		answered := sendAway(member, jsonRequest(t, http.MethodPost, short.URL.JoinPath(labelsAPIPath).String(),
			`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"Unasked","parent":null}`))
		held.Accepted(t)
		_, err := alexMail.Users.Labels.Create("me", &gmail.Label{Name: "Elsewhere"}).Do()
		require.NoError(t, err)

		// When Gmail refuses its access token, and Google's token endpoint
		// does not answer.
		token := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)
		held.Answer(t, http.StatusUnauthorized)
		got := <-answered
		token.Release(t)

		// Then the provider is busy, and amplop shows the label made there.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/mail-provider-busy", problem)
		labelPlace(t, api, member, "Elsewhere")
	})

	// A client that leaves does not stop the change it asked for: amplop
	// shows the label Gmail made.
	t.Run("client left", func(t *testing.T) {
		// Given a new label Gmail made, its answer held there.
		held := deployment.Gmail.Hold(t, http.MethodPost, labelsPath)
		ctx, leave := context.WithCancel(t.Context())
		defer leave()
		answered := sendAway(member, jsonRequest(t, http.MethodPost, api.URL.JoinPath(labelsAPIPath).String(),
			`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"Trip","parent":null}`).WithContext(ctx))
		held.Accepted(t)

		// When the client leaves, and Gmail answers after that.
		leave()
		require.ErrorIs(t, (<-answered).err, context.Canceled)
		held.Release(t)

		// Then amplop comes to show the label.
		require.Eventually(t, func() bool {
			for _, saved := range placeNames(t, api, member) {
				if saved.Name == "Trip" {
					return true
				}
			}
			return false
		}, 10*time.Second, 20*time.Millisecond, "amplop does not show the label")
	})

	// A label made whose list after fails is no label amplop saved, so the
	// failure is answered; when the change failed too, its refusal is.
	t.Run("list after fails", func(t *testing.T) {
		create := func(name string, status int) awayAnswer {
			// The connector lists the labels before it creates one, then
			// amplop lists them after.
			before := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
			after := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
			request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(labelsAPIPath).String(),
				`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"`+name+`","parent":null}`)
			answered := sendAway(member, servertest.ExpectStatus(request, status))
			before.Release(t)
			after.Answer(t, http.StatusBadRequest)
			return <-answered
		}

		made := create("Unsaved", http.StatusInternalServerError)
		taken := create("taken", http.StatusUnprocessableEntity)

		require.NoError(t, made.err)
		assert.Equal(t, http.StatusInternalServerError, made.status, string(made.body))
		require.NoError(t, taken.err)
		require.Equal(t, http.StatusUnprocessableEntity, taken.status, string(taken.body))
		_, location := problemOf(t, taken.body)
		assert.Equal(t, "body.name", location)
		assert.Contains(t, api.Logs(), `level=WARN msg="label change not saved after failing"`)
	})

	// A delete that stopped part way leaves what Gmail kept, and asking
	// again finishes it.
	t.Run("delete stopped", func(t *testing.T) {
		old := createLabel(t, api, member, alexAccount, "Old", nil)
		child := createLabel(t, api, member, alexAccount, "Child", &old.ID)
		gmailLabels, err := alexMail.Users.Labels.List("me").Do()
		require.NoError(t, err)
		var childID string
		for _, l := range gmailLabels.Labels {
			if l.Name == "Old/Child" {
				childID = l.Id
			}
		}
		require.NotEmpty(t, childID)
		held := deployment.Gmail.Hold(t, http.MethodDelete, labelsPath+"/"+childID)

		// Gmail's refusal is an error amplop does not expect, so the first
		// delete answers 500.
		request := jsonRequest(t, http.MethodDelete, api.URL.JoinPath(labelsAPIPath, old.ID.String()).String(), "")
		stopped := sendAway(member, servertest.ExpectStatus(request, http.StatusInternalServerError))
		held.Answer(t, http.StatusBadRequest)
		first := <-stopped
		afterStop := placeNames(t, api, member)
		status, raw := changeLabel(t, api, member, http.MethodDelete, labelsAPIPath+"/"+old.ID.String(), "")
		var deleted struct{ Data struct{ Deleted []uuid.UUID } }
		require.NoError(t, json.Unmarshal(raw, &deleted))

		require.NoError(t, first.err)
		assert.Equal(t, http.StatusInternalServerError, first.status, string(first.body))
		assert.NotContains(t, afterStop, child.ID)
		assert.Contains(t, afterStop, old.ID)
		require.Equal(t, http.StatusOK, status, string(raw))
		assert.Equal(t, []uuid.UUID{old.ID}, deleted.Data.Deleted)
		assert.NotContains(t, placeNames(t, api, member), old.ID)
	})

	// Access removed after Gmail made the label shows in the list after,
	// and the answer names the account's state as it does for the change.
	t.Run("access removed before the list after", func(t *testing.T) {
		// Given a label Gmail made, the list after it held.
		before := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
		after := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
		request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(labelsAPIPath).String(),
			`{"accountId":`+strconv.FormatInt(alexAccount, 10)+`,"name":"Made","parent":null}`)
		answered := sendAway(member, request)
		before.Release(t)
		after.Accepted(t)

		// When the member removes amplop's access, and Gmail refuses the
		// list's access token.
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, alexAccount))
		after.Answer(t, http.StatusUnauthorized)
		got := <-answered

		// Then the request says the account needs reconnecting, and so do
		// the member's accounts.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusConflict, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/account-needs-reconnect", problem)
		assert.Equal(t, "needs-reconnect", listAccounts(t, api, member)[0].Status)
	})

	// A change Gmail refused, of an account disconnected meanwhile, leaves no
	// labels to save, which is nothing to warn of.
	t.Run("disconnected after the change failed", func(t *testing.T) {
		// Given a label of an account of the administrator's own that Gmail
		// refused to make, the list after it held.
		admin := deployment.Admin(t)
		require.Equal(t, "connected", connectAs(t, deployment, api, admin, connect, "blair@example.com"))
		deployment.WaitForJobs(t)
		account := listAccounts(t, api, admin)[0].ID
		before := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
		change := deployment.Gmail.Hold(t, http.MethodPost, labelsPath)
		after := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
		logged := len(api.Logs())
		request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(labelsAPIPath).String(),
			`{"accountId":`+strconv.FormatInt(account, 10)+`,"name":"Refused","parent":null}`)
		answered := sendAway(admin, servertest.ExpectStatus(request, http.StatusInternalServerError))
		before.Release(t)
		change.Answer(t, http.StatusBadRequest)
		after.Accepted(t)

		// When the account is disconnected before the list comes.
		disconnect(t, api, admin, account)
		after.Release(t)
		got := <-answered

		// Then the refusal is answered, and no line warns of the labels.
		require.NoError(t, got.err)
		assert.Equal(t, http.StatusInternalServerError, got.status, string(got.body))
		assert.NotContains(t, api.Logs()[logged:], "label change not saved after failing")
	})
}
