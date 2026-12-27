package apitests

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

const (
	verifyEmailPath        = "/verify-email"
	verificationPath       = "/api/v0/account/email-verification"
	verificationRedeemPath = "/api/v0/email-verifications/redeem"
	verificationCleanup    = "amplop.cleanup.email-verification-links"
)

// The problem types of email verification's refusals.
const (
	alreadyVerifiedType   = "/api/v0/problems/email-already-verified"
	notConfiguredType     = "/api/v0/problems/system-email-not-configured"
	verificationLimitType = "/api/v0/problems/email-verification-throttled"
	emailNotSentType      = "/api/v0/problems/email-not-sent"
	linkInvalidType       = "/api/v0/problems/email-verification-link-invalid"
)

// lockAccount locks an account's users row, as a request and a redeem do.
const lockAccount = "SELECT id FROM users WHERE id = $1 FOR UPDATE"

// savedLink is a row of email_verification_links.
type savedLink struct {
	TokenHash []byte
	UserID    int64
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// savedLinks returns every saved verification link, oldest first.
func savedLinks(t *testing.T, deployment *servertest.Deployment) []savedLink {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT token_hash, user_id, email, created_at, expires_at FROM transient.email_verification_links ORDER BY created_at, token_hash")
	require.NoError(t, err)
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[savedLink])
	require.NoError(t, err)
	for i := range links {
		links[i].CreatedAt, links[i].ExpiresAt = links[i].CreatedAt.UTC(), links[i].ExpiresAt.UTC()
	}
	return links
}

// verificationRequest returns a request for a verification link on api.
func verificationRequest(t *testing.T, api *servertest.Copy) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(verificationPath).String(), "")
}

// redeemRequest returns a request that redeems secret on api.
func redeemRequest(t *testing.T, api *servertest.Copy, secret string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(verificationRedeemPath).String(), `{"secret":"`+secret+`"}`)
}

// answerOf sends request with client and returns the whole answer.
func answerOf(t *testing.T, client *http.Client, request *http.Request) awayAnswer {
	t.Helper()
	got := <-sendAway(client, request)
	require.NoError(t, got.err)
	return got
}

// requestLink asks api for a verification link as client, and requires
// it sent.
func requestLink(t *testing.T, api *servertest.Copy, client *http.Client) {
	t.Helper()
	status, body := sendRequest(t, client, verificationRequest(t, api))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
}

// verifiedEvent is an email-verified audit event.
type verifiedEvent struct {
	Actor  *int64
	Target int64
	At     time.Time
}

// verifiedEvents returns the email-verified audit events, oldest first.
func verifiedEvents(t *testing.T, deployment *servertest.Deployment) []verifiedEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT actor_user_id, target_user_id, occurred_at FROM audit_events WHERE action = 'email-verified' ORDER BY id")
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[verifiedEvent])
	require.NoError(t, err)
	for i := range events {
		events[i].At = events[i].At.UTC()
	}
	return events
}

// verifiedAt returns the account's saved verified time, nil for none.
func verifiedAt(t *testing.T, deployment *servertest.Deployment, id int64) *time.Time {
	t.Helper()
	var at *time.Time
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT email_verified_at FROM users WHERE id = $1", id).Scan(&at))
	if at != nil {
		utc := at.UTC()
		at = &utc
	}
	return at
}

// A request emails one link to the account's own address and saves only
// the secret's hash, for that account, for 24 hours; a second request
// sends another secret, keeps the first link, and counts no other
// account's links.
func TestEmailVerificationRequest(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	id := adminID(t, deployment)
	deployment.Clock.Advance(30 * time.Minute)
	at := deployment.Clock.Now()

	status, body := sendRequest(t, admin, verificationRequest(t, api))

	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, `{"data":{"address":"`+servertest.AdminEmail+`"}}`, string(body))
	messages := mailServer.Messages()
	require.Len(t, messages, 1)
	assert.Equal(t, servertest.AdminEmail, messages[0].To)
	assert.Equal(t, "Verify your email address for amplop", messageSubject(t, messages[0]))
	secret := linkSecret(t, messages[0], verifyEmailPath)
	assert.Equal(t, "Someone asked amplop at "+servertest.PublicURL+" to verify this email address.\r\n\r\n"+
		"To verify it, open this link and select Verify email:\r\n\r\n"+
		servertest.PublicURL+"/verify-email#secret="+secret+"\r\n\r\n"+
		"The link expires in 24 hours. If you didn't ask for this, you can ignore this email.\r\n", messageText(t, messages[0]))
	raw, err := base64.RawURLEncoding.Strict().DecodeString(secret)
	require.NoError(t, err)
	hash := sha256.Sum256(raw)
	assert.Equal(t, []savedLink{{hash[:], id, servertest.AdminEmail, at, at.Add(24 * time.Hour)}}, savedLinks(t, deployment))
	assert.NotContains(t, deployment.Logs(), secret)

	// Another account's links, a full 15 minutes' worth, leave room for
	// this account's second request: each account counts its own.
	member := deployment.Member(t)
	_, err = deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE email = $1", servertest.MemberEmail)
	require.NoError(t, err)
	for range 3 {
		requestLink(t, api, member)
	}
	requestLink(t, api, admin)
	require.Len(t, mailServer.Messages(), 5)
	assert.NotEqual(t, secret, linkSecret(t, mailServer.Messages()[4], verifyEmailPath))
	assert.Len(t, savedLinks(t, deployment), 5)
}

// The older of two links verifies the account at the clock's time, from a
// browser signed in to another account, whose session it leaves as it
// was; it records one event with no actor and keeps every link. The same
// link sent again, e.g. after a lost answer, and the other link then
// succeed, keep the verified time, and record no second event.
func TestEmailVerificationRedeem(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	id := adminID(t, deployment)
	member := memberID(t, deployment, servertest.MemberEmail)
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.email_verification_links (token_hash, user_id, email, created_at, expires_at)
		VALUES (decode('00', 'hex'), $1, $2, $3, $4)`, member, servertest.MemberEmail, deployment.Clock.Now(), deployment.Clock.Now().Add(24*time.Hour))
	require.NoError(t, err)
	for range 2 {
		requestLink(t, api, admin)
	}
	first, second := linkSecret(t, mailServer.Messages()[0], verifyEmailPath), linkSecret(t, mailServer.Messages()[1], verifyEmailPath)
	deployment.Clock.Advance(time.Hour)
	at := deployment.Clock.Now()
	memberClient := deployment.Member(t)

	got := answerOf(t, memberClient, redeemRequest(t, api, first))

	require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
	assert.JSONEq(t, `{"data":{"status":"verified"}}`, string(got.body))
	assert.Empty(t, got.header.Values("Set-Cookie"))
	var memberSession struct{ Data struct{ Email string } }
	getJSON(t, memberClient, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &memberSession)
	assert.Equal(t, servertest.MemberEmail, memberSession.Data.Email)
	assert.Equal(t, &at, verifiedAt(t, deployment, id))
	assert.Equal(t, []verifiedEvent{{nil, id, at}}, verifiedEvents(t, deployment))
	links := savedLinks(t, deployment)
	require.Len(t, links, 3)
	assert.Equal(t, member, links[0].UserID)
	var adminSession struct{ Data struct{ EmailVerified bool } }
	getJSON(t, admin, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &adminSession)
	assert.True(t, adminSession.Data.EmailVerified)

	deployment.Clock.Advance(time.Hour)
	visitor := servertest.NewClient(t)
	for _, secret := range []string{first, second} {
		status, body := sendRequest(t, visitor, redeemRequest(t, api, secret))
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.JSONEq(t, `{"data":{"status":"verified"}}`, string(body))
	}
	assert.Equal(t, &at, verifiedAt(t, deployment, id))
	assert.Equal(t, []verifiedEvent{{nil, id, at}}, verifiedEvents(t, deployment))
	assert.Len(t, savedLinks(t, deployment), 3)
}

// Each refused request answers its reason, and saves and sends nothing.
func TestEmailVerificationRequestRefused(t *testing.T) {
	t.Parallel()

	// An account verified some other way, e.g. by an operator in the
	// database, is told so, though its links would also refuse a fourth.
	t.Run("already verified", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := useMailServer(t, api, admin)
		for range 3 {
			requestLink(t, api, admin)
		}
		_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = $2 WHERE id = $1", adminID(t, deployment), deployment.Clock.Now())
		require.NoError(t, err)

		status, body := sendRequest(t, admin, verificationRequest(t, api))

		require.Equal(t, http.StatusConflict, status, "body: %s", body)
		typ, _ := problemOf(t, body)
		assert.Equal(t, alreadyVerifiedType, typ)
		assert.Len(t, savedLinks(t, deployment), 3)
		assert.Len(t, mailServer.Messages(), 3)
	})

	// With no settings every request answers the same, and none counts:
	// the fourth would be over the limit if links were saved.
	t.Run("no system email", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		_, err := deployment.DB.Exec(t.Context(), "DELETE FROM system_email")
		require.NoError(t, err)

		for range 4 {
			status, body := sendRequest(t, admin, verificationRequest(t, api))
			require.Equal(t, http.StatusConflict, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, notConfiguredType, typ)
		}
		assert.Empty(t, savedLinks(t, deployment))
	})

	// A failed send keeps its link, which counts; the fourth in 15 minutes
	// is refused with the wait, and one fits once the first is 15 minutes
	// old. The template's settings point at a port where nothing listens,
	// and each failed request's log line names the connect step.
	t.Run("throttled", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)

		for range 3 {
			before := len(api.Logs())
			status, body := sendRequest(t, admin, verificationRequest(t, api))
			require.Equal(t, http.StatusBadGateway, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, emailNotSentType, typ)
			assert.Equal(t, "send failed at connect", loggedCause(t, api.Logs()[before:], "email-not-sent"))
			deployment.Clock.Advance(time.Minute)
		}
		require.Len(t, savedLinks(t, deployment), 3)

		got := answerOf(t, admin, verificationRequest(t, api))

		require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
		typ, _ := problemOf(t, got.body)
		assert.Equal(t, verificationLimitType, typ)
		assert.Equal(t, "720", got.header.Get("Retry-After"))
		assert.Len(t, savedLinks(t, deployment), 3)

		deployment.Clock.Advance(12 * time.Minute)
		status, body := sendRequest(t, admin, verificationRequest(t, api))
		assert.Equal(t, http.StatusBadGateway, status, "body: %s", body)
		assert.Len(t, savedLinks(t, deployment), 4)
	})
}

// Every link that cannot verify answers the same, and saves nothing; a
// link just inside its lifetime works with no session.
func TestEmailVerificationRedeemRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		after  time.Duration
		change string
		secret func(string) string
	}{
		{name: "expired", after: 24 * time.Hour},
		{name: "address changed", change: "UPDATE users SET email = 'new@example.com' WHERE id = $1"},
		{name: "deactivated in the database", change: "UPDATE users SET deactivated_at = now() WHERE id = $1"},
		{name: "unknown", secret: func(string) string { return base64.RawURLEncoding.EncodeToString(make([]byte, 32)) }},
		{name: "malformed", secret: func(s string) string { return s + "A" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := useMailServer(t, api, admin)
			id := adminID(t, deployment)
			requestLink(t, api, admin)
			secret := linkSecret(t, mailServer.Messages()[0], verifyEmailPath)
			if c.secret != nil {
				secret = c.secret(secret)
			}
			if c.change != "" {
				_, err := deployment.DB.Exec(t.Context(), c.change, id)
				require.NoError(t, err)
			}
			deployment.Clock.Advance(c.after)

			status, body := sendRequest(t, servertest.NewClient(t), redeemRequest(t, api, secret))

			require.Equal(t, http.StatusNotFound, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, linkInvalidType, typ)
			assert.Nil(t, verifiedAt(t, deployment, id))
			assert.Len(t, savedLinks(t, deployment), 1)
			assert.Empty(t, verifiedEvents(t, deployment))
		})
	}

	// A link just inside its lifetime works, and needs no session.
	t.Run("just before expiry", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := useMailServer(t, api, admin)
		requestLink(t, api, admin)
		deployment.Clock.Advance(24*time.Hour - time.Microsecond)

		status, body := sendRequest(t, servertest.NewClient(t), redeemRequest(t, api, linkSecret(t, mailServer.Messages()[0], verifyEmailPath)))

		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.NotNil(t, verifiedAt(t, deployment, adminID(t, deployment)))
	})
}

// An account's requests and redeems take turns on its row, which they
// lock before the links it owns.
func TestEmailVerificationWaits(t *testing.T) {
	t.Parallel()

	// Two requests at once with room for one: the second counts the first's
	// link.
	t.Run("two requests at once", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		useMailServer(t, api, admin)
		for range 2 {
			requestLink(t, api, admin)
		}
		holder := takeLocks(t, deployment, lockAccount, adminID(t, deployment))

		got := make([]awayAnswer, 2)
		var sends []<-chan error
		for i := range got {
			sends = append(sends, postgrestest.Blocked(t, deployment.DB,
				sendInto(&got[i], deployment.Admin(t), verificationRequest(t, api)),
				"request %d did not wait for the account's row", i))
		}
		require.NoError(t, holder.Rollback(t.Context()))
		for _, sent := range sends {
			require.NoError(t, postgrestest.Receive(t, sent, "a request did not end"))
		}

		assert.ElementsMatch(t, []int{http.StatusOK, http.StatusTooManyRequests}, []int{got[0].status, got[1].status})
		assert.Len(t, savedLinks(t, deployment), 3)
	})

	// A link deleted while its redeem waited for the account's row, e.g. by
	// a deactivation followed by a reactivation, verifies nothing.
	t.Run("link gone meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := useMailServer(t, api, admin)
		id := adminID(t, deployment)
		requestLink(t, api, admin)
		holder := takeLocks(t, deployment, lockAccount, id)

		var got awayAnswer
		redeemed := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, servertest.NewClient(t), redeemRequest(t, api, linkSecret(t, mailServer.Messages()[0], verifyEmailPath))),
			"the redeem did not wait for the account's row")
		_, err := holder.Exec(t.Context(), "DELETE FROM transient.email_verification_links WHERE user_id = $1", id)
		require.NoError(t, err)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, redeemed, "the redeem did not end"))

		require.Equal(t, http.StatusNotFound, got.status, "body: %s", got.body)
		assert.Nil(t, verifiedAt(t, deployment, id))
		assert.Empty(t, verifiedEvents(t, deployment))
	})

	// A member deactivated while their request waited gets no link and no
	// mail, and the answer is a signed-out one.
	t.Run("deactivated meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := useMailServer(t, api, deployment.Admin(t))
		id := memberID(t, deployment, servertest.MemberEmail)
		// Unverified, so a request that missed the deactivation would send
		// a link rather than answer already verified.
		_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE id = $1", id)
		require.NoError(t, err)
		holder := takeLocks(t, deployment, lockAccount, id)

		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, deployment.Member(t), verificationRequest(t, api)),
			"the request did not wait for the account's row")
		_, err = holder.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", id)
		require.NoError(t, err)
		_, err = holder.Exec(t.Context(), "DELETE FROM transient.sessions WHERE user_id = $1", id)
		require.NoError(t, err)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

		require.Equal(t, http.StatusUnauthorized, got.status, "body: %s", got.body)
		cookies := answer{Header: got.header}.Cookies()
		require.Len(t, cookies, 1)
		assert.Equal(t, sessionCookieName, cookies[0].Name)
		assert.Negative(t, cookies[0].MaxAge)
		assert.Empty(t, savedLinks(t, deployment))
		assert.Empty(t, mailServer.Messages())
	})

	// A request that waited behind whatever verified its account is
	// refused: no link is left for a verified account.
	t.Run("verified meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := useMailServer(t, api, admin)
		id := adminID(t, deployment)
		holder := takeLocks(t, deployment, lockAccount, id)

		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, deployment.Admin(t), verificationRequest(t, api)),
			"the request did not wait for the account's row")
		_, err := holder.Exec(t.Context(), "UPDATE users SET email_verified_at = now() WHERE id = $1", id)
		require.NoError(t, err)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

		require.Equal(t, http.StatusConflict, got.status, "body: %s", got.body)
		typ, _ := problemOf(t, got.body)
		assert.Equal(t, alreadyVerifiedType, typ)
		assert.Empty(t, savedLinks(t, deployment))
		assert.Empty(t, mailServer.Messages())
	})

	// A redeem that waited behind whatever verified its account reads that
	// once it has the row: it keeps the earlier time, records no event, and
	// keeps the link.
	t.Run("redeem: verified meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := useMailServer(t, api, admin)
		id := adminID(t, deployment)
		requestLink(t, api, admin)
		earlier := deployment.Clock.Now()
		deployment.Clock.Advance(time.Hour)
		holder := takeLocks(t, deployment, lockAccount, id)

		var got awayAnswer
		redeemed := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, servertest.NewClient(t), redeemRequest(t, api, linkSecret(t, mailServer.Messages()[0], verifyEmailPath))),
			"the redeem did not wait for the account's row")
		_, err := holder.Exec(t.Context(), "UPDATE users SET email_verified_at = $2 WHERE id = $1", id, earlier)
		require.NoError(t, err)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, redeemed, "the redeem did not end"))

		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.Equal(t, &earlier, verifiedAt(t, deployment, id))
		assert.Empty(t, verifiedEvents(t, deployment))
		assert.Len(t, savedLinks(t, deployment), 1)
	})

	// While a redeem waits for the account's row, it holds no lock on the
	// account's links: the account's row comes first.
	t.Run("lock order", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := useMailServer(t, api, admin)
		id := adminID(t, deployment)
		requestLink(t, api, admin)
		holder := takeLocks(t, deployment, lockAccount, id)

		var got awayAnswer
		redeemed := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, servertest.NewClient(t), redeemRequest(t, api, linkSecret(t, mailServer.Messages()[0], verifyEmailPath))),
			"the redeem did not wait for the account's row")
		_, err := deployment.DB.Exec(t.Context(), "SELECT 1 FROM transient.email_verification_links WHERE user_id = $1 FOR UPDATE NOWAIT", id)
		assert.NoError(t, err, "the waiting redeem already holds the link's row")
		require.NoError(t, holder.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, redeemed, "the redeem did not end"))

		assert.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
	})
}

// A write refused at its last statement or at commit, by a trigger in the
// test's own database, is a fixed 500 and leaves everything as it was.
func TestEmailVerificationRollsBack(t *testing.T) {
	t.Parallel()
	const refuse = `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`

	// A redeem's last write records the event, after it saved the verified
	// time.
	for _, c := range []struct{ name, trigger string }{
		{"redeem: event not recorded", "CREATE TRIGGER refuse_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
		{"redeem: commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON audit_events DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := useMailServer(t, api, admin)
			id := adminID(t, deployment)
			requestLink(t, api, admin)
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			request := servertest.ExpectStatus(redeemRequest(t, api, linkSecret(t, mailServer.Messages()[0], verifyEmailPath)), http.StatusInternalServerError)
			status, body := sendRequest(t, servertest.NewClient(t), request)

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused")
			assert.Nil(t, verifiedAt(t, deployment, id))
			assert.Empty(t, verifiedEvents(t, deployment))
			assert.Len(t, savedLinks(t, deployment), 1)
		})
	}

	// A request saves the link and its count. Its commit refused, neither
	// stays, and no email goes: the email is sent only once the link is saved
	// for good.
	t.Run("request: commit refused", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := useMailServer(t, api, admin)
		_, err := deployment.DB.Exec(t.Context(), refuse+"CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON transient.email_verification_links DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()")
		require.NoError(t, err)

		status, body := sendRequest(t, admin, servertest.ExpectStatus(verificationRequest(t, api), http.StatusInternalServerError))

		require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
		assert.NotContains(t, string(body), "write refused")
		assert.Empty(t, savedLinks(t, deployment))
		assert.Zero(t, countAttempts(t, deployment, verificationAttempts))
		assert.Empty(t, mailServer.Messages())
	})
}

// A deactivation deletes a member's verification links and not their count,
// so being deactivated and reactivated gives no one more links to send.
func TestEmailVerificationCountOutlivesLinks(t *testing.T) {
	t.Parallel()
	// Given an unverified member with as many links as 15 minutes allow
	// (emailverification's MaxBurstLinks).
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin, id := deployment.Admin(t), memberID(t, deployment, servertest.MemberEmail)
	useMailServer(t, api, admin)
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE id = $1", id)
	require.NoError(t, err)
	member := servertest.NewClient(t)
	status, body := postSignIn(t, api, member, servertest.MemberEmail, servertest.MemberPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	for range 3 {
		requestLink(t, api, member)
	}

	// When they are deactivated, reactivated, and signed in again, and ask
	// for another.
	for _, action := range []string{"deactivate", "reactivate"} {
		status, body = changeMember(t, api, admin, id, action)
		require.Equal(t, http.StatusOK, status, "body: %s", body)
	}
	require.Empty(t, savedLinks(t, deployment))
	status, body = postSignIn(t, api, member, servertest.MemberEmail, servertest.MemberPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	got := answerOf(t, member, verificationRequest(t, api))

	// Then the links they had still count.
	require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
	typ, _ := problemOf(t, got.body)
	assert.Equal(t, verificationLimitType, typ)
	assert.Empty(t, savedLinks(t, deployment))
}

// The worker's cleanup deletes links that expired an hour or more ago,
// through more than one batch, and keeps the rest.
func TestEmailVerificationCleanup(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	id := adminID(t, deployment)
	now := deployment.Clock.Now()
	// More expired links than one batch deletes.
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.email_verification_links (token_hash, user_id, email, created_at, expires_at)
		SELECT sha256(n::text::bytea), $1, $2, $3::timestamptz - interval '2 days', $3::timestamptz - interval '1 hour'
		FROM generate_series(1, 1001) AS n`, id, servertest.AdminEmail, now)
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), `INSERT INTO transient.email_verification_links (token_hash, user_id, email, created_at, expires_at)
		VALUES (decode('01', 'hex'), $1, $2, $3::timestamptz - interval '2 days', $3::timestamptz - interval '59 minutes'),
			(decode('02', 'hex'), $1, $2, $3, $3::timestamptz + interval '1 day')`, id, servertest.AdminEmail, now)
	require.NoError(t, err)

	_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), verificationCleanup)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	links := savedLinks(t, deployment)
	require.Len(t, links, 2)
	assert.Equal(t, [][]byte{{1}, {2}}, [][]byte{links[0].TokenHash, links[1].TokenHash})
}
