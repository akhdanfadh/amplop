package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

const dismissRestoreNoticePath = "/api/v0/restore-notice/dismiss"

// restoreNotice is the notice of a restore a session's read holds.
type restoreNotice struct {
	RestoredAt  time.Time  `json:"restoredAt"`
	DataAsOf    *time.Time `json:"dataAsOf"`
	DismissedAt *time.Time `json:"dismissedAt"`
}

// readRestoreNotice returns the notice client's session on api holds, nil for
// none.
func readRestoreNotice(t *testing.T, api *servertest.Copy, client *http.Client) *restoreNotice {
	t.Helper()
	var current struct {
		Data struct{ RestoreNotice *restoreNotice }
	}
	getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	return current.Data.RestoreNotice
}

// giveRestoreNotices gives every account of the deployment the notice of a
// restore recorded now, straight in its database, while a copy runs: a recorded
// restore, which [TestRestoreNotice] holds, signs everyone out.
func giveRestoreNotices(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE database_generation SET restored_at = $1", deployment.Clock.Now())
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), "INSERT INTO restore_notices (user_id) SELECT id FROM users")
	require.NoError(t, err)
}

// dismissRestoreNotice dismisses the notice of client's account on api.
func dismissRestoreNotice(t *testing.T, api *servertest.Copy, client *http.Client) {
	t.Helper()
	status, body := sendRequest(t, client, jsonRequest(t, http.MethodPost, api.URL.JoinPath(dismissRestoreNoticePath).String(), ""))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
}

// After a recorded restore every account of the restored data has a notice with
// the restore's times, a deactivated one too, which reads it once it is active
// again. The restore starts maintenance as well: without it, ending it fails.
func TestRestoreNotice(t *testing.T) {
	t.Parallel()
	// Given a backup with a deactivated member, whose newest job run is a day
	// old.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := memberID(t, deployment, servertest.MemberEmail)
	_, err := deployment.DB.Exec(t.Context(), deactivateMember, member)
	require.NoError(t, err)
	dataAsOf := deployment.Clock.Now().AddDate(0, 0, -1).Truncate(time.Millisecond)
	_, err = deployment.DB.Exec(t.Context(), "INSERT INTO dbos.workflow_status (workflow_uuid, name, status, created_at) VALUES ('newest', 'a job', 'SUCCESS', $1)", dataAsOf.UnixMilli())
	require.NoError(t, err)

	// When it is restored and recorded, the member is reactivated, and
	// maintenance ends.
	api = restoreBackup(t, deployment, api, true)
	_, err = deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = NULL WHERE id = $1", member)
	require.NoError(t, err)
	keepPasswords(t, deployment)
	_, err = deployment.EndMaintenance(t)
	require.NoError(t, err)

	// Then
	want := &restoreNotice{RestoredAt: deployment.Clock.Now(), DataAsOf: &dataAsOf}
	assert.Equal(t, want, readRestoreNotice(t, api, signInAdmin(t, deployment, api)))
	client, _ := signInAs(t, api, servertest.MemberEmail, "after the restore")
	assert.Equal(t, want, readRestoreNotice(t, api, client))
}

// An account made since the restore has no notice.
func TestRestoreNoticeNewAccount(t *testing.T) {
	t.Parallel()
	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	giveRestoreNotices(t, deployment)

	// When
	_, err := deployment.DB.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) SELECT 'new@example.com', password_hash, role, $2 FROM users WHERE id = $1", memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now())
	require.NoError(t, err)
	newcomer, _ := signInAs(t, api, "new@example.com", "a new account")

	// Then
	assert.Nil(t, readRestoreNotice(t, api, newcomer))
}

// The notice says so when nothing tells the time of the restored data.
func TestRestoreNoticeTimeUnknown(t *testing.T) {
	t.Parallel()
	// Given a restore of data that held no job run.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	giveRestoreNotices(t, deployment)

	// When
	got := readRestoreNotice(t, api, deployment.Member(t))

	// Then
	assert.Equal(t, &restoreNotice{RestoredAt: deployment.Clock.Now()}, got)
}

// A dismissal holds in every session of the account and for no other account,
// and a repeat keeps its time.
func TestDismissRestoreNotice(t *testing.T) {
	t.Parallel()
	// Given a member with a notice, signed in twice.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	giveRestoreNotices(t, deployment)
	restoredAt := deployment.Clock.Now()
	other, _ := signInAs(t, api, servertest.MemberEmail, "another browser")

	// When they dismiss it, and again a minute later.
	deployment.Clock.Advance(time.Minute)
	dismissedAt := deployment.Clock.Now()
	dismissRestoreNotice(t, api, deployment.Member(t))
	deployment.Clock.Advance(time.Minute)
	dismissRestoreNotice(t, api, deployment.Member(t))

	// Then
	assert.Equal(t, &restoreNotice{RestoredAt: restoredAt, DismissedAt: &dismissedAt}, readRestoreNotice(t, api, other))
	assert.Equal(t, &restoreNotice{RestoredAt: restoredAt}, readRestoreNotice(t, api, deployment.Admin(t)))
}

// A second restore brings a dismissed notice back, with its own time.
func TestRestoreNoticeAgain(t *testing.T) {
	t.Parallel()
	// Given an administrator who dismissed the notice of a restore.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	giveRestoreNotices(t, deployment)
	dismissRestoreNotice(t, api, deployment.Admin(t))
	require.NotNil(t, readRestoreNotice(t, api, deployment.Admin(t)).DismissedAt)

	// When a backup made since is restored.
	deployment.Clock.Advance(time.Hour)
	api = restoreBackup(t, deployment, api, true)

	// Then
	notice := readRestoreNotice(t, api, signInAdmin(t, deployment, api))
	require.NotNil(t, notice)
	assert.Nil(t, notice.DismissedAt)
	assert.Equal(t, deployment.Clock.Now(), notice.RestoredAt)
}

// A notice that can't be read or dismissed answers 500, never as if there were
// none, and the log says why.
func TestRestoreNoticeFails(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, change, method, path, logged string }{
		{"the restore's times can't be read", "ALTER TABLE database_generation RENAME COLUMN data_as_of TO hidden",
			http.MethodGet, "/api/v0/sessions/current", "read the last restore: "},
		{"the notice can't be read", "ALTER TABLE restore_notices RENAME COLUMN dismissed_at TO hidden",
			http.MethodGet, "/api/v0/sessions/current", "read restore notice: "},
		{"the dismissal can't be saved", "ALTER TABLE restore_notices RENAME COLUMN dismissed_at TO hidden",
			http.MethodPost, dismissRestoreNoticePath, "dismiss restore notice: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			giveRestoreNotices(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), c.change)
			require.NoError(t, err)

			// When
			request := jsonRequest(t, c.method, api.URL.JoinPath(c.path).String(), "")
			status, body := sendRequest(t, deployment.Member(t), servertest.ExpectStatus(request, http.StatusInternalServerError))

			// Then
			assert.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.Contains(t, deployment.Logs(), c.logged)
		})
	}
}
