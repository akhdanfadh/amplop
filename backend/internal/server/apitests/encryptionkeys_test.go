package apitests

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// firstKey is the key a copy of the kit has unless its settings give others,
// thirty-two bytes of 1, and otherKey is thirty-two bytes of 2. Their IDs are
// what the command under "Encryption keys" in backend/README.md prints for
// them.
const (
	firstKey   = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	firstKeyID = "72cd6e8422c407fb"
	otherKey   = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="
	otherKeyID = "75877bb41d393b5f"
	// thirdKey is thirty-two bytes of 3, under which nothing is stored.
	thirdKey = "AwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwM="
)

// everySecret is how a start names the secrets of [storeEverySecret].
const everySecret = "authenticator secrets: 2, unconfirmed backup codes: 1, system email password: 1, " +
	"replaced system email passwords: 1, connected account tokens: 1, removed account tokens: 1"

// What a start logs or returns about the keys, by the part that no other
// line holds.
const (
	launchedLine   = "DBOS launched"
	unneededLine   = "no stored secrets need this lost key any more"
	untestedLine   = "system email is marked as untested"
	checkFailed    = "check the stored secrets: "
	keyMissingText = "AMPLOP_ENCRYPTION_KEYS lacks a key that stored secrets need: "
)

// damagePassword changes one byte of the saved system email password, as a
// failing disk could, so no key opens it.
const damagePassword = "UPDATE system_email SET password_ciphertext = set_byte(password_ciphertext, 20, get_byte(password_ciphertext, 20) # 1)"

// openedLine returns what a start logs for a key at position in the list,
// which opened secrets, as the log writes them.
func openedLine(keyID string, position int, secrets string) string {
	return `level=INFO msg="stored secrets opened" key_id=` + keyID + " list_position=" + strconv.Itoa(position) + " secrets=" + secrets
}

// lostLine returns what a start logs for secrets under a key named as lost.
func lostLine(keyID, secrets string) string {
	return `level=WARN msg="some stored secrets cannot be opened: AMPLOP_LOST_KEY_IDS names their key as lost" key_id=` + keyID + ` secrets="` + secrets + `"`
}

// withKeys returns the options of a copy in role with the key list keys, and
// lost as the IDs of the keys lost for good.
func withKeys(role servertest.Role, keys, lost string) servertest.CopyOptions {
	return servertest.CopyOptions{Role: role, RequestTimeout: enrollmentTime,
		Settings: map[string]string{"AMPLOP_ENCRYPTION_KEYS": keys, "AMPLOP_LOST_KEY_IDS": lost}}
}

// warningsOf returns the warnings c logged, but for the one that a test's
// build has no web app.
func warningsOf(c *servertest.Copy) []string {
	return slices.DeleteFunc(logLines(c.Logs(), "level=WARN"), func(line string) bool {
		return strings.Contains(line, "this build has no web app")
	})
}

// storeEverySecret returns a deployment with Gmail whose database holds at
// least one secret of every kind, all under [firstKey] and all still of use
// to amplop: the administrator's authenticator, the member's unfinished one
// with its backup codes waiting, a system email password and the one it
// replaced, whose notice no worker will send, and the tokens of two Gmail
// accounts, one of them disconnected with no worker running, so its removal
// waits. The administrator's replacement backup codes wait too, which
// are stored with no sealed copy and so need no key. No copy runs.
func storeEverySecret(t *testing.T) *servertest.Deployment {
	t.Helper()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))
	member, admin := deployment.Member(t), deployment.Admin(t)
	checkEnrollmentCode(t, deployment, api, member, startEnrollment(t, api, member, servertest.MemberPassword))
	status, body := sendRequest(t, admin, totpRequest(t, api, replacementPath, "code", deployment.AdminCode(t)))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	for _, host := range []string{"smtp.example.com", "mail.example.com"} {
		replaceSystemEmail(t, deployment, api, signInSettings(systememail.Server{Host: host, Port: 587, Security: systememail.SecuritySTARTTLS}))
	}
	// A copy that runs jobs would send the notice and drop the replaced
	// password, so the next start would have none to count.
	_, err := deployment.DB.Exec(t.Context(), "DELETE FROM dbos.workflow_status WHERE name = $1", changeNoticeWorkflow)
	require.NoError(t, err)
	disconnect(t, api, member, connectGmail(t, deployment, api, member))
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", "blair@example.com"))
	api.Stop(t)
	return deployment
}

// waitingRemoval returns a deployment whose member disconnected a Gmail
// account with no worker running, so its removal, under [firstKey], waits.
// No copy runs.
func waitingRemoval(t *testing.T) *servertest.Deployment {
	t.Helper()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))
	member := deployment.Member(t)
	disconnect(t, api, member, connectGmail(t, deployment, api, member))
	api.Stop(t)
	require.Equal(t, 1, removalCount(t, deployment))
	return deployment
}

// removalCount returns how many removed accounts' tokens are stored.
func removalCount(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM account_removals").Scan(&count))
	return count
}

// refuseAccount marks account as one whose token Google refused, as a sync
// does.
func refuseAccount(t *testing.T, deployment *servertest.Deployment, account int64) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = $1 WHERE id = $2", deployment.Clock.Now(), account)
	require.NoError(t, err)
}

// A start in any role opens every secret amplop stored, of each kind, and
// says how many each key opened.
func TestStoredSecretsOpened(t *testing.T) {
	t.Parallel()
	// Given a secret of every kind.
	deployment := storeEverySecret(t)
	for name, role := range everyRole {
		t.Run(name, func(t *testing.T) {
			// When a copy starts with their key. Without Gmail it leaves the
			// removal waiting, for the next role to count.
			options := withKeys(role, firstKey, "")
			options.Settings["AMPLOP_GOOGLE_CLIENT_ID"] = ""
			options.Settings["AMPLOP_GOOGLE_CLIENT_SECRET"] = ""
			options.Settings["AMPLOP_GOOGLE_BASE_URL"] = ""
			c := deployment.StartCopy(t, options)

			// Then it opens them all.
			assert.Contains(t, c.Logs(), openedLine(firstKeyID, 1, `"`+everySecret+`"`))
			assert.Empty(t, warningsOf(c))
			assert.Equal(t, role != servertest.API, strings.Contains(c.Logs(), launchedLine), "a copy that runs jobs launches DBOS")
			c.Stop(t)
		})
	}
}

// A start in any role without the key of a stored secret stops before any
// job runs, and names the key, what it holds, and the setting to use if it
// is lost.
func TestEncryptionKeyMissing(t *testing.T) {
	t.Parallel()
	// Given a secret of every kind, under one key.
	deployment := storeEverySecret(t)
	for name, role := range everyRole {
		t.Run(name, func(t *testing.T) {
			// When a copy starts with another key alone.
			refused := deployment.LaunchCopy(t, withKeys(role, otherKey, ""))
			err := refused.WaitExit(t)

			// Then it stops before any job, and the removal still waits.
			require.EqualError(t, err, keyMissingText+firstKeyID+" ("+everySecret+"). Add the key to the end of the list. If it is lost for good, set AMPLOP_LOST_KEY_IDS="+firstKeyID)
			assert.Contains(t, refused.Logs(), openedLine(otherKeyID, 1, "none"))
			assert.NotContains(t, refused.Logs(), launchedLine)
			assert.NotContains(t, refused.Logs(), `msg="amplop is ready"`)
			assert.Equal(t, 1, removalCount(t, deployment))
			assert.Equal(t, storedSecretCount(t, deployment), namedSecretCount(t, err.Error()),
				"a new kind of secret joins its feature's StoredSecrets and this test's data")
		})
	}
}

// storedSecretCount returns how many sealed secrets deployment's database
// holds, whatever their kind: backend/README.md, "Migrations", says how the
// column of one is named. It fails the test for a column that holds none.
func storedSecretCount(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), `
SELECT format('SELECT count(%I) FROM %I.%I', column_name, table_schema, table_name)
FROM information_schema.columns WHERE column_name LIKE '%ciphertext'`)
	require.NoError(t, err)
	var queries []string
	for rows.Next() {
		var query string
		require.NoError(t, rows.Scan(&query))
		queries = append(queries, query)
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, queries)

	sum := 0
	for _, query := range queries {
		var count int
		require.NoError(t, deployment.DB.QueryRow(t.Context(), query).Scan(&count))
		assert.Positive(t, count, "%s: a new kind of secret joins its feature's StoredSecrets and this test's data", query)
		sum += count
	}
	return sum
}

// namedSecretCount returns how many secrets refusal, a start's error for one
// missing key, names between its brackets, e.g. 3 for "(authenticator
// secrets: 2, system email password: 1)".
func namedSecretCount(t *testing.T, refusal string) int {
	t.Helper()
	_, after, _ := strings.Cut(refusal, "(")
	named, _, found := strings.Cut(after, ")")
	require.True(t, found, refusal)
	sum := 0
	for kind := range strings.SplitSeq(named, ", ") {
		_, number, _ := strings.Cut(kind, ": ")
		count, err := strconv.Atoi(number)
		require.NoError(t, err)
		sum += count
	}
	return sum
}

// Once the missing key is back in the list, the work that waited for it goes
// on.
func TestEncryptionKeyAddedBack(t *testing.T) {
	t.Parallel()
	// Given a removed account's token, and a start its missing key stopped.
	deployment := waitingRemoval(t)
	require.ErrorContains(t, deployment.LaunchCopy(t, withKeys(servertest.All, otherKey, "")).WaitExit(t), keyMissingText)

	// When a copy starts with the key added, last.
	c := deployment.StartCopy(t, withKeys(servertest.All, otherKey+","+firstKey, ""))
	deployment.WaitForJobs(t)

	// Then it opens everything, and Google is asked to end the access.
	assert.Contains(t, c.Logs(), openedLine(otherKeyID, 1, "none"))
	assert.Contains(t, c.Logs(), openedLine(firstKeyID, 2, `"authenticator secrets: 1, removed account tokens: 1"`))
	assert.Empty(t, warningsOf(c))
	assert.Contains(t, c.Logs(), "outcome=revoked")
	assert.Equal(t, 1, deployment.Gmail.Requests(http.MethodPost, revokePath))
	assert.Zero(t, removalCount(t, deployment))
}

// A start without a key that the operator named as lost goes on, warns of
// what stays closed, and gives up the work that needed the key.
func TestEncryptionKeyLost(t *testing.T) {
	t.Parallel()
	// Given a removed account's token.
	deployment := waitingRemoval(t)

	// When a copy starts without its key, which is named as lost.
	c := deployment.StartCopy(t, withKeys(servertest.All, otherKey, firstKeyID))
	deployment.WaitForJobs(t)

	// Then it warns, and the token goes without a word to Google.
	assert.Contains(t, c.Logs(), lostLine(firstKeyID, "authenticator secrets: 1, removed account tokens: 1"))
	assert.NotContains(t, c.Logs(), unneededLine)
	assert.Contains(t, c.Logs(), "outcome=unreadable")
	assert.Zero(t, deployment.Gmail.Requests(http.MethodPost, revokePath))
	assert.Zero(t, removalCount(t, deployment))
}

// A start that lacks one key more than those named as lost names only that
// one, and gives the setting whole, so copying it keeps the names it has.
func TestEncryptionKeyMissingBesideLost(t *testing.T) {
	t.Parallel()
	// Given an authenticator secret under each of two keys.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, withKeys(servertest.API, otherKey+","+firstKey, ""))
	startEnrollment(t, api, deployment.Member(t), servertest.MemberPassword)

	// When a copy starts without either, and one is named as lost.
	err := deployment.LaunchCopy(t, withKeys(servertest.API, thirdKey, firstKeyID)).WaitExit(t)

	// Then
	require.EqualError(t, err, keyMissingText+otherKeyID+" (authenticator secrets: 1). Add the key to the end of the list. If it is lost for good, set AMPLOP_LOST_KEY_IDS="+firstKeyID+","+otherKeyID)
}

// A start says when the ID of a key named as lost can leave the setting, and
// why. A key that is in the list too is used.
func TestLostKeyIDUnneeded(t *testing.T) {
	t.Parallel()
	// Given a stored authenticator secret.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	for _, c := range []struct{ name, lost, warning string }{
		{"a key that is in the list", firstKeyID,
			"this key for stored secrets is in AMPLOP_ENCRYPTION_KEYS, so it is not lost; remove its ID from AMPLOP_LOST_KEY_IDS"},
		{"a key nothing is stored under", otherKeyID, unneededLine + "; remove it from AMPLOP_LOST_KEY_IDS"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When a copy starts with its key, and a key named as lost.
			api := deployment.StartCopy(t, withKeys(servertest.API, firstKey, c.lost))

			// Then it opens the secret, and says why the ID can go.
			assert.Contains(t, api.Logs(), openedLine(firstKeyID, 1, `"authenticator secrets: 1"`))
			warnings := warningsOf(api)
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], `level=WARN msg="`+c.warning+`" key_id=`+c.lost)
		})
	}
}

// A damaged secret, which its own key no longer opens, stops no start: the
// start warns of it and counts it.
func TestStoredSecretDamaged(t *testing.T) {
	t.Parallel()
	// Given two authenticator secrets, one of them damaged.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	first := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))
	startEnrollment(t, first, deployment.Member(t), servertest.MemberPassword)
	first.Stop(t)
	_, err := deployment.DB.Exec(t.Context(), damageSecrets+" WHERE user_id = $1", adminID(t, deployment))
	require.NoError(t, err)

	// When a copy starts with their key.
	c := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))

	// Then it opens the other one, and warns of the damaged one.
	assert.Contains(t, c.Logs(), openedLine(firstKeyID, 1, `"authenticator secrets: 1"`))
	warnings := warningsOf(c)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], `msg="some stored secrets cannot be opened: their key is in AMPLOP_ENCRYPTION_KEYS, so they were changed or damaged in the database" key_id=`+
		firstKeyID+` secrets="authenticator secrets: 1"`)
}

// A start asks for no key of a secret amplop does not need, which can stay
// stored for good.
func TestSecretsOfNoUse(t *testing.T) {
	t.Parallel()
	both := withKeys(servertest.API, otherKey+","+firstKey, "")
	for _, c := range []struct {
		name string
		// given stores, for the member, a secret of no use under [otherKey]
		// and nothing else under it.
		given func(t *testing.T, deployment *servertest.Deployment, member *http.Client)
	}{
		{"an authenticator whose setup expired", func(t *testing.T, deployment *servertest.Deployment, member *http.Client) {
			api := deployment.StartCopy(t, both)
			startEnrollment(t, api, member, servertest.MemberPassword)
			api.Stop(t)
			deployment.Clock.Advance(enrollmentLifetime)
		}},
		{"backup codes that stopped waiting", func(t *testing.T, deployment *servertest.Deployment, member *http.Client) {
			before := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))
			secret := startEnrollment(t, before, member, servertest.MemberPassword)
			before.Stop(t)
			api := deployment.StartCopy(t, both)
			checkEnrollmentCode(t, deployment, api, member, secret)
			api.Stop(t)
			deployment.Clock.Advance(enrollmentLifetime)
		}},
		{"the token of an account that needs a reconnect", func(t *testing.T, deployment *servertest.Deployment, member *http.Client) {
			api := deployment.StartCopy(t, both)
			refuseAccount(t, deployment, connectGmail(t, deployment, api, member))
			api.Stop(t)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given one under a key of its own.
			deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
			c.given(t, deployment, deployment.Member(t))

			// When a copy starts without that key.
			api := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))

			// Then it is ready, and says nothing of it.
			assert.Empty(t, warningsOf(api))
			assert.NotContains(t, api.Logs(), otherKeyID)
		})
	}
}

// A start still asks for the key of a token that a disconnect on another
// copy moves while the start lists the stored secrets.
func TestStoredSecretMoved(t *testing.T) {
	t.Parallel()
	// Given a connected account under a key the next copy lacks, and that
	// copy's start, which waits for a disconnect that holds the accounts.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	before := deployment.StartCopy(t, withKeys(servertest.API, otherKey+","+firstKey, ""))
	connectGmail(t, deployment, before, deployment.Member(t))
	before.Stop(t)
	tx, err := deployment.DB.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { tx.Rollback(context.Background()) }) //nolint:errcheck // Its error only says the transaction already ended.
	_, err = tx.Exec(t.Context(), "LOCK TABLE connected_accounts IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	started := deployment.LaunchCopy(t, withKeys(servertest.API, firstKey, ""))
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the start did not wait for the accounts")

	// When the disconnect moves the token and commits.
	_, err = tx.Exec(t.Context(), `
WITH gone AS (
    DELETE FROM connected_accounts
    RETURNING user_id, id, provider, oauth_subject, refresh_token_key_id, refresh_token_ciphertext)
INSERT INTO account_removals (user_id, account_id, provider, oauth_subject, refresh_token_key_id, refresh_token_ciphertext)
SELECT user_id, id, provider, oauth_subject, refresh_token_key_id, refresh_token_ciphertext FROM gone`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(t.Context()))

	// Then the start is refused, and names the token's key.
	require.ErrorContains(t, started.WaitExit(t), otherKeyID+" (removed account tokens: 1)")
}

// A start still asks for the key of a system email password that a save on
// another copy replaces while the start lists the stored secrets.
func TestReplacedPasswordMoved(t *testing.T) {
	t.Parallel()
	// Given a saved password under a key the next copy lacks, and that copy's
	// start, which waits for a save that holds the settings.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	before := deployment.StartCopy(t, withKeys(servertest.API, otherKey+","+firstKey, ""))
	replaceSystemEmail(t, deployment, before, signInSettings(systememail.Server{Host: "smtp.example.com", Port: 587, Security: systememail.SecuritySTARTTLS}))
	before.Stop(t)
	save := takeLocks(t, deployment, "LOCK TABLE system_email IN ACCESS EXCLUSIVE MODE")
	started := deployment.LaunchCopy(t, withKeys(servertest.API, firstKey, ""))
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the start did not wait for the settings")

	// When the save moves the password to the replaced settings and commits.
	_, err := save.Exec(t.Context(), `
INSERT INTO system_email_replacements (host, port, security, username, password_key_id, password_ciphertext, from_address, from_name)
SELECT host, port, security, username, password_key_id, password_ciphertext, from_address, from_name FROM system_email`)
	require.NoError(t, err)
	_, err = save.Exec(t.Context(), "UPDATE system_email SET username = NULL, password_key_id = NULL, password_ciphertext = NULL")
	require.NoError(t, err)
	require.NoError(t, save.Commit(t.Context()))

	// Then the start is refused, and names the password's key.
	require.ErrorContains(t, started.WaitExit(t), otherKeyID+" (replaced system email passwords: 1)")
}

// Disconnecting an account whose token Google refused and no key opens keeps
// nothing of the token, so no later start asks for its key.
func TestDisconnectRefusedUnreadable(t *testing.T) {
	t.Parallel()
	// Given an account Google refused, its token under a key the list no
	// longer has, and a copy that runs no jobs.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	before := deployment.StartCopy(t, withKeys(servertest.API, otherKey+","+firstKey, ""))
	member := deployment.Member(t)
	account := connectGmail(t, deployment, before, member)
	refuseAccount(t, deployment, account)
	before.Stop(t)
	api := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))

	// When the member disconnects it.
	disconnect(t, api, member, account)

	// Then no token and no job to revoke it are saved, only the jobs that
	// delete the account's content and take its messages out of the search
	// index, and the next start is ready.
	assert.Zero(t, removalCount(t, deployment))
	removals, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(accountRemovalWorkflow))
	require.NoError(t, err)
	assert.Empty(t, removals)
	runStatus(t, deployment, "amplop.account-content-deletion")
	runStatus(t, deployment, "amplop.search-account-removal")
	assert.Empty(t, warningsOf(deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))))
}

// Disconnecting an account whose token Google refused still asks Google to
// end the access while a key opens the token, as the web app says it does.
func TestDisconnectRefused(t *testing.T) {
	t.Parallel()
	// Given an account Google refused.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	c := deployment.StartCopy(t, withKeys(servertest.All, firstKey, ""))
	member := deployment.Member(t)
	account := connectGmail(t, deployment, c, member)
	deployment.WaitForJobs(t)
	refuseAccount(t, deployment, account)

	// When the member disconnects it.
	disconnect(t, c, member, account)
	deployment.WaitForJobs(t)

	// Then Google is asked once.
	assert.Equal(t, 1, deployment.Gmail.Requests(http.MethodPost, revokePath))
	assert.Contains(t, c.Logs(), "outcome=revoked")
}

// A start with no key that opens the system email password marks the tested
// settings as untested, which pauses open registration before a visitor
// meets it, and says so once. A start that is refused leaves them as they
// are.
func TestSystemEmailUnreadableAtStart(t *testing.T) {
	t.Parallel()
	server := systememail.Server{Host: "smtp.example.com", Port: 587, Security: systememail.SecuritySTARTTLS}
	for _, c := range []struct {
		name       string
		settings   map[string]any
		change     string // what happens to the database before the start
		keys, lost string
		refused    string // what the start's error holds, empty if it is ready
		status     string // registration's, after the start
	}{
		{"password with its key: open", signInSettings(server), "", firstKey, "", "", "open"},
		{"key missing: start refused, still open", signInSettings(server), "", otherKey, "", keyMissingText, "open"},
		{"key named as lost: paused", signInSettings(server), "", otherKey, firstKeyID, "", "paused"},
		{"password damaged: paused", signInSettings(server), damagePassword, firstKey, "", "", "paused"},
		{"no password: open", plainSettings(server), "", otherKey, firstKeyID, "", "open"},
		{"key named as lost, mark not saved: start fails", signInSettings(server),
			refuseWrites + "CREATE TRIGGER refuse_write BEFORE UPDATE ON system_email FOR EACH ROW EXECUTE FUNCTION refuse_write()",
			otherKey, firstKeyID, "mark unreadable system email: ", "open"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given system email settings that passed a test, and open
			// registration.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			before := deployment.StartCopy(t, withKeys(servertest.API, firstKey, ""))
			admin := deployment.Admin(t)
			status, body := saveSystemEmail(t, before, admin, c.settings)
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			markTested(t, deployment)
			status, body = sendRequest(t, admin, settingsSave(t, before, openBody))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			_, err := deployment.DB.Exec(t.Context(), c.change)
			require.NoError(t, err)

			// When a copy starts.
			started := deployment.LaunchCopy(t, withKeys(servertest.API, c.keys, c.lost))
			if c.refused != "" {
				require.ErrorContains(t, started.WaitExit(t), c.refused)
			} else {
				started.WaitReady(t)
			}

			// Then registration is as the row says, and only a start that
			// paused it says so, not the next one.
			assert.Equal(t, c.status, readRegistration(t, before, admin).Status)
			if c.status != "paused" {
				assert.NotContains(t, started.Logs(), untestedLine)
				return
			}
			assert.Len(t, logLines(started.Logs(), untestedLine), 1)
			assert.NotContains(t, deployment.StartCopy(t, withKeys(servertest.API, c.keys, c.lost)).Logs(), untestedLine)
		})
	}
}

// A start stops when it can't read the system email settings again, once the
// check of the keys has read them, rather than leave them marked as tested.
func TestSystemEmailUnreadAtMark(t *testing.T) {
	t.Parallel()
	// Given saved settings that can be read once: a view stands in the table's
	// place, and counts the reads.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	before := deployment.StartCopy(t, servertest.CopyOptions{})
	replaceSystemEmail(t, deployment, before, noMailServer())
	before.Stop(t)
	_, err := deployment.DB.Exec(t.Context(), `
ALTER TABLE system_email RENAME TO saved_system_email;
CREATE SEQUENCE system_email_reads;
CREATE FUNCTION first_read() RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
    IF nextval('system_email_reads') > 1 THEN RAISE EXCEPTION 'second read refused'; END IF;
    RETURN true;
END $$;
CREATE VIEW system_email AS
SELECT host, port, security, username, password_key_id, password_ciphertext, from_address, from_name, tested_at, revision, saved_at, saved_by_user_id
FROM saved_system_email WHERE first_read()`)
	require.NoError(t, err)

	// When a copy starts.
	err = deployment.LaunchCopy(t, servertest.CopyOptions{}).WaitExit(t)

	// Then it stops, saying at which step.
	require.ErrorContains(t, err, "mark unreadable system email: ")
	assert.ErrorContains(t, err, "second read refused")
}

// A start that can't read one of the stored secrets' tables stops, rather
// than run with secrets it did not check.
func TestStoredSecretsUnreadable(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	for _, table := range []struct{ schema, name string }{
		{"public", "user_totp"},
		{"transient", "totp_waiting_backup_codes"},
		{"public", "system_email"},
		{"public", "system_email_replacements"},
		{"public", "connected_accounts"},
		{"public", "account_removals"},
	} {
		t.Run(table.name, func(t *testing.T) {
			// Given a database without the table.
			_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE "+table.schema+"."+table.name+" RENAME TO gone")
			require.NoError(t, err)
			defer func() {
				_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE "+table.schema+".gone RENAME TO "+table.name)
				require.NoError(t, err)
			}()

			// When a copy starts.
			err = deployment.LaunchCopy(t, servertest.CopyOptions{}).WaitExit(t)

			// Then it stops, saying at which step.
			require.ErrorContains(t, err, checkFailed)
			assert.ErrorContains(t, err, table.name)
		})
	}
}
