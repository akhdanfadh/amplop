package apitests

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// behindProxy are the options of a copy that takes a client's address from
// the X-Forwarded-For header of a request from this machine.
var behindProxy = servertest.CopyOptions{Settings: map[string]string{"AMPLOP_TRUSTED_PROXIES": "127.0.0.1/32"}}

// sendThrottledType is the problem type of a send over a limit.
const sendThrottledType = "/api/v0/problems/send-throttled"

// from makes request one that addr sent through the proxy [behindProxy]
// trusts, and returns it.
func from(addr string, request *http.Request) *http.Request {
	request.Header.Set("X-Forwarded-For", addr)
	return request
}

// Each limit answers as usual until its number of attempts is made, then
// refuses with how long to wait: a second before that it still refuses, and
// after it the next attempt is answered as usual. A refused attempt does not
// count. Only requests and the clock bring it there.
func TestAttemptLimits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		max    int           // the attempts the limit takes in window
		window time.Duration // how long it counts one
		// every is the time between two attempts. It leaves room under the
		// other limits on the same attempts, and is at least the second in
		// which the kit's limit on requests takes one more.
		every   time.Duration
		served  int    // the status while there is room
		refused string // the problem type of the refusal
		// start returns the deployment and what makes attempt i on it.
		start func(t *testing.T) (*servertest.Deployment, func(i int) awayAnswer)
	}{
		{"sign-in, one email from one client", pairFailures, 15 * time.Minute, time.Minute, http.StatusUnauthorized, signInThrottledType, func(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			return deployment, func(int) awayAnswer {
				return answerOf(t, deployment.Client, signInRequest(t, api, servertest.MemberEmail, "a wrong password"))
			}
		}},
		// session's clientLimit.
		{"sign-in, any email from one client", 50, 15 * time.Minute, time.Second, http.StatusUnauthorized, signInThrottledType, func(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			return deployment, func(i int) awayAnswer {
				return answerOf(t, deployment.Client, signInRequest(t, api, fmt.Sprintf("visitor%d@example.org", i), "a wrong password"))
			}
		}},
		// session's clientLimit, which setup shares.
		{"setup", 50, 15 * time.Minute, time.Second, http.StatusForbidden, signInThrottledType, func(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
			deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
			api := deployment.StartCopy(t, withSetupToken)
			return deployment, func(int) awayAnswer {
				return answerOf(t, deployment.Client, setupRequest(t, api, "a-wrong-setup-token-of-32-characters", setupEmail, setupPassword))
			}
		}},
		{"two-factor codes", codeFailures, 15 * time.Minute, time.Minute, http.StatusUnprocessableEntity, codeThrottledType, wrongCodes},
		{"two-factor codes in a day", dailyCodeFailures, 24 * time.Hour, 4 * time.Minute, http.StatusUnprocessableEntity, codeThrottledType, wrongCodes},
		// registration's MaxClientRequests.
		{"registration, one client", 10, 15 * time.Minute, time.Minute, http.StatusOK, registrationThrottledType, func(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			openRegistration(t, api, deployment.Admin(t))
			return deployment, func(i int) awayAnswer {
				return answerOf(t, deployment.Client, linkRequest(t, api, fmt.Sprintf("visitor%d@example.org", i)))
			}
		}},
		// registration's MaxInstanceRequests. The email's own limit skips all
		// but the first requests, which count here all the same.
		{"registration, everyone", 50, time.Hour, time.Second, http.StatusOK, registrationThrottledType, func(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, behindProxy)
			openRegistration(t, api, deployment.Admin(t))
			return deployment, func(i int) awayAnswer {
				return answerOf(t, deployment.Client, from(fmt.Sprintf("192.0.2.%d", 1+i), linkRequest(t, api, "visitor@example.org")))
			}
		}},
		// passwordreset's MaxClientRequests.
		{"password reset, one client", 10, 15 * time.Minute, time.Minute, http.StatusAccepted, resetThrottledType, func(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			return deployment, func(i int) awayAnswer {
				return answerOf(t, deployment.Client, resetRequest(t, api, fmt.Sprintf("visitor%d@example.org", i)))
			}
		}},
		// emailverification's MaxDailyLinks. The template's mail server
		// answers no one, and a link whose send failed counts.
		{"verification links in a day", 10, 24 * time.Hour, 6 * time.Minute, http.StatusBadGateway, verificationLimitType, func(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			return deployment, func(int) awayAnswer { return answerOf(t, admin, verificationRequest(t, api)) }
		}},
		// outgoingmessage's limits.
		{"sending", 30, 15 * time.Minute, time.Second, http.StatusCreated, sendThrottledType, sends},
		{"sending in a day", 200, 24 * time.Hour, 31 * time.Second, http.StatusCreated, sendThrottledType, sends},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given as many attempts as the limit takes.
			deployment, attempt := c.start(t)
			for i := range c.max {
				got := attempt(i)
				require.Equal(t, c.served, got.status, "attempt %d, body: %s", i, got.body)
				deployment.Clock.Advance(c.every)
			}

			// When one more is made, another a second before the wait it names
			// is over, and one when it is.
			refused := attempt(c.max)
			require.Equal(t, http.StatusTooManyRequests, refused.status, "body: %s", refused.body)
			wait := retryAfter(t, refused.header)
			deployment.Clock.Advance(wait - time.Second)
			early := attempt(c.max)
			deployment.Clock.Advance(time.Second)
			later := attempt(c.max)

			// Then the wait lasts until the first attempt leaves the window.
			assert.Equal(t, c.window-time.Duration(c.max)*c.every, wait)
			typ, _ := problemOf(t, refused.body)
			assert.Equal(t, c.refused, typ)
			assert.Equal(t, http.StatusTooManyRequests, early.status, "body: %s", early.body)
			assert.Equal(t, c.served, later.status, "body: %s", later.body)
		})
	}
}

// wrongCodes returns a deployment whose member has two-factor on, and what
// sends one wrong code as them.
func wrongCodes(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
	m := newTOTPMember(t)
	return m.deployment, func(int) awayAnswer {
		return answerOf(t, m.client, totpRequest(t, m.api, disablePath, "code", wrongCode(t, m.deployment, m.secret)))
	}
}

// sends returns a deployment whose member connected Gmail, and what sends
// one message as them. No worker takes the messages.
func sends(t *testing.T) (*servertest.Deployment, func(int) awayAnswer) {
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	return deployment, func(int) awayAnswer {
		request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(sendPath).String(), draftBody(account, "Lunch"))
		request.Header.Set("Idempotency-Key", uuid.New().String())
		return answerOf(t, member, request)
	}
}

// An inbox past its limit gets no more mail, while whoever asks gets the
// usual answer: the answer must not tell that the email has an account, or
// had mail before. Asking on past the limit does not make it last longer.
func TestInboxLimits(t *testing.T) {
	t.Parallel()
	registrationMail := func(email string) func(t *testing.T) (*servertest.Deployment, *smtptest.Server, func()) {
		return func(t *testing.T) (*servertest.Deployment, *smtptest.Server, func()) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := openRegistration(t, api, deployment.Admin(t))
			return deployment, mailServer, func() {
				got := answerOf(t, deployment.Client, linkRequest(t, api, email))
				require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
				assert.JSONEq(t, requestedBody, string(got.body))
			}
		}
	}
	resetMail := func(t *testing.T) (*servertest.Deployment, *smtptest.Server, func()) {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
		mailServer := useMailServer(t, api, deployment.Admin(t))
		return deployment, mailServer, func() {
			got := answerOf(t, deployment.Client, resetRequest(t, api, servertest.MemberEmail))
			require.Equal(t, http.StatusAccepted, got.status, "body: %s", got.body)
			assert.JSONEq(t, requestedBody, string(got.body))
			deployment.WaitForJobs(t)
		}
	}
	for _, c := range []struct {
		name string
		// max is the mails the inbox gets in window: registration's
		// MaxBurstEmails and MaxDailyEmails, passwordreset's MaxBurstLinks
		// and MaxDailyLinks.
		max    int
		window time.Duration
		every  time.Duration // between two mails, which leaves room under the other limits
		// start returns the deployment, its mail server, and what asks for a
		// mail once.
		start func(t *testing.T) (*servertest.Deployment, *smtptest.Server, func())
	}{
		{"registration links", 3, time.Hour, time.Minute, registrationMail("visitor@example.org")},
		{"registration links in a day", 5, 24 * time.Hour, 21 * time.Minute, registrationMail("visitor@example.org")},
		{"registration notices", 3, time.Hour, time.Minute, registrationMail(servertest.MemberEmail)},
		{"reset links", 3, time.Hour, time.Minute, resetMail},
		{"reset links in a day", 5, 24 * time.Hour, 21 * time.Minute, resetMail},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an inbox that got as many mails as its limit takes.
			deployment, mailServer, ask := c.start(t)
			before := len(mailServer.Messages())
			for i := range c.max {
				ask()
				require.Len(t, mailServer.Messages()[before:], i+1)
				deployment.Clock.Advance(c.every)
			}

			// When one more is asked for at once, another a second before the
			// first mail leaves the window, and one when it does.
			ask()
			atOnce := len(mailServer.Messages()) - before
			deployment.Clock.Advance(c.window - time.Duration(c.max)*c.every - time.Second)
			ask()
			early := len(mailServer.Messages()) - before
			deployment.Clock.Advance(time.Second)
			ask()
			later := len(mailServer.Messages()) - before

			// Then only the last is sent.
			assert.Equal(t, []int{c.max, c.max, c.max + 1}, []int{atOnce, early, later})
		})
	}
}

// One home connection has a whole IPv6 /64, so all its addresses are one
// client to every limit that counts a visitor, and the next /64 is another.
func TestLimitsCountIPv6Prefix(t *testing.T) {
	t.Parallel()
	// Two addresses of one /64, and one of the next.
	const first, second, stranger = "2001:db8:1:2::1", "2001:db8:1:2:ffff::9", "2001:db8:1:3::1"
	for _, c := range []struct {
		name    string
		max     int // the attempts one client may make
		served  int
		refused string
		// start prepares api for request, which returns attempt i.
		start   func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy)
		request func(t *testing.T, api *servertest.Copy, i int) *http.Request
	}{
		{"sign-in", pairFailures, http.StatusUnauthorized, signInThrottledType, nil, func(t *testing.T, api *servertest.Copy, _ int) *http.Request {
			return signInRequest(t, api, servertest.MemberEmail, "a wrong password")
		}},
		// registration's MaxClientRequests.
		{"registration", 10, http.StatusOK, registrationThrottledType, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
			openRegistration(t, api, deployment.Admin(t))
		}, func(t *testing.T, api *servertest.Copy, i int) *http.Request {
			return linkRequest(t, api, fmt.Sprintf("visitor%d@example.org", i))
		}},
		// passwordreset's MaxClientRequests.
		{"password reset", 10, http.StatusAccepted, resetThrottledType, nil, func(t *testing.T, api *servertest.Copy, i int) *http.Request {
			return resetRequest(t, api, fmt.Sprintf("visitor%d@example.org", i))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given as many attempts as one client may make, from two addresses
			// of one /64 in turn.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, behindProxy)
			if c.start != nil {
				c.start(t, deployment, api)
			}
			for i := range c.max {
				addr := []string{first, second}[i%2]
				got := answerOf(t, deployment.Client, from(addr, c.request(t, api, i)))
				require.Equal(t, c.served, got.status, "attempt %d, body: %s", i, got.body)
			}

			// When each address and one of the next /64 make another.
			var refused []awayAnswer
			for _, addr := range []string{first, second} {
				refused = append(refused, answerOf(t, deployment.Client, from(addr, c.request(t, api, c.max))))
			}
			other := answerOf(t, deployment.Client, from(stranger, c.request(t, api, c.max)))

			// Then only the next /64 is served.
			for _, got := range refused {
				require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
				typ, _ := problemOf(t, got.body)
				assert.Equal(t, c.refused, typ)
			}
			assert.Equal(t, c.served, other.status, "body: %s", other.body)
		})
	}
}

// A password reset forgets its member's failed sign-ins for their client
// too, so a client at its limit because of them is served again.
func TestPasswordResetFreesClient(t *testing.T) {
	t.Parallel()
	// Given a client at its limit (session's clientLimit), some of whose
	// failures are for the member's email, and the member's reset link.
	const clientFailures = 50
	deployment, api, _, secret := linkedDeployment(t)
	saveSignInFailures(t, deployment, servertest.MemberEmail, visitorClient, pairFailures, deployment.Clock.Now())
	saveSignInFailures(t, deployment, "other@example.org", visitorClient, clientFailures-pairFailures, deployment.Clock.Now())
	status, body := postSignIn(t, api, deployment.Client, servertest.AdminEmail, servertest.AdminPassword)
	require.Equal(t, http.StatusTooManyRequests, status, "body: %s", body)

	// When the member resets their password.
	status, body = sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	deployment.WaitForJobs(t)

	// Then the client's next sign-in is checked, whoever's it is.
	status, body = postSignIn(t, api, deployment.Client, servertest.AdminEmail, servertest.AdminPassword)
	assert.Equal(t, http.StatusCreated, status, "body: %s", body)
}

// A request that ends while its attempt is being saved made no guess, so it
// must not count, though PostgreSQL may save the attempt after all.
func TestAttemptCommitUnanswered(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		attempts savedAttempts
		// start returns a copy, the member's browser on it, and their
		// request, which saves one of attempts before it checks anything.
		start func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client, *http.Request)
	}{
		{"sign-in", signInAttempts, func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client, *http.Request) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			return deployment, api, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)
		}},
		{"two-factor code", codeAttempts, func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client, *http.Request) {
			m := newTOTPMember(t)
			client := servertest.NewClient(t)
			startCodeSignIn(t, m.api, client, servertest.MemberEmail)
			return m.deployment, m.api, client, codeRequest(t, m.api, m.code(t))
		}},
	} {
		for _, refused := range []bool{false, true} {
			name := c.name + " is given back"
			if refused {
				name = c.name + " that cannot be given back is logged"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				// Given a request whose attempt is saved and being committed.
				deployment, api, client, request := c.start(t)
				before := countAttempts(t, deployment, c.attempts)
				triggers := c.attempts.holdCommit()
				if refused {
					triggers += refuseWrites + c.attempts.refuseDelete()
				}
				_, err := deployment.DB.Exec(t.Context(), triggers)
				require.NoError(t, err)
				holder := takeLocks(t, deployment, "SELECT pg_advisory_xact_lock($1)", commitLock)
				away, leave := context.WithCancel(t.Context())
				defer leave()
				var got awayAnswer
				sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, client, request.WithContext(away)), "the commit did not wait")

				// When the client leaves, and the commit goes through only once
				// the server gives the attempt back.
				leave()
				require.ErrorIs(t, postgrestest.Receive(t, sent, "the client did not leave"), context.Canceled)
				require.EventuallyWithT(t, func(collect *assert.CollectT) {
					var waiting int
					require.NoError(collect, deployment.DB.QueryRow(t.Context(),
						"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND backend_type = 'client backend'").Scan(&waiting))
					assert.Equal(collect, 2, waiting, "the commit, and the give-back behind its lock")
				}, signInWait, signInPoll, "the give-back did not wait for the commit")
				require.NoError(t, holder.Rollback(t.Context()))

				// Then, once the server is done with the request, nothing counts,
				// and the log says the client left. An attempt the database keeps
				// is an error, which names it.
				ended := "msg=request method=POST path=" + request.URL.Path + " "
				var line string
				require.Eventually(t, func() bool {
					lines := logLines(api.Logs(), ended)
					if len(lines) == 0 {
						return false
					}
					line = lines[len(lines)-1]
					return strings.Contains(line, "status=499") || strings.Contains(line, "status=500")
				}, signInWait, signInPoll, "the request did not end")
				if refused {
					assert.Contains(t, line, "status=500")
					assert.Contains(t, api.Logs(), "give back attempt ")
					assert.Contains(t, api.Logs(), "write refused")
					assert.Equal(t, before+1, countAttempts(t, deployment, c.attempts))
					return
				}
				assert.Contains(t, line, "status=499")
				assert.Contains(t, api.Logs(), `level=INFO msg="client closed request"`)
				assert.Equal(t, before, countAttempts(t, deployment, c.attempts))
			})
		}
	}
}

// Attempts can hold the email and the address of someone who is no member,
// so the worker's cleanup deletes one an hour after the last limit stopped
// counting it, and not before.
func TestAttemptCleanup(t *testing.T) {
	t.Parallel()
	of := func(attempts savedAttempts) func(*testing.T, *servertest.Deployment) int {
		return func(t *testing.T, deployment *servertest.Deployment) int {
			return countAttempts(t, deployment, attempts)
		}
	}
	for _, c := range []struct {
		name   string
		window time.Duration // the longest that counts the attempt
		count  func(t *testing.T, deployment *servertest.Deployment) int
		// start returns the deployment and what makes one attempt on it.
		start func(t *testing.T) (*servertest.Deployment, func())
	}{
		{"a wrong password", 15 * time.Minute, of(signInAttempts), func(t *testing.T) (*servertest.Deployment, func()) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			return deployment, func() {
				status, body := postSignIn(t, api, deployment.Client, "nobody@example.org", "a wrong password")
				require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
			}
		}},
		{"a wrong code", 24 * time.Hour, of(codeAttempts), func(t *testing.T) (*servertest.Deployment, func()) {
			deployment, attempt := wrongCodes(t)
			return deployment, func() { require.Equal(t, http.StatusUnprocessableEntity, attempt(0).status) }
		}},
		{"a registration request", 24 * time.Hour, countMailedRegistrations, func(t *testing.T) (*servertest.Deployment, func()) {
			deployment, ask := registrations(t)
			return deployment, ask
		}},
		// Only the limits on the client and on everyone count it.
		{"a skipped registration request", time.Hour, countSkippedRegistrations, func(t *testing.T) (*servertest.Deployment, func()) {
			deployment, ask := registrations(t)
			for range 3 { // registration's MaxBurstEmails
				ask()
			}
			return deployment, ask
		}},
		{"a request for a reset link", 15 * time.Minute, func(t *testing.T, deployment *servertest.Deployment) int {
			return len(countedRequests(t, deployment))
		}, func(t *testing.T) (*servertest.Deployment, func()) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			return deployment, func() { askResetLink(t, deployment, api, "nobody@example.org") }
		}},
		{"a reset link", 24 * time.Hour, func(t *testing.T, deployment *servertest.Deployment) int {
			return len(countedLinks(t, deployment))
		}, func(t *testing.T) (*servertest.Deployment, func()) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			return deployment, func() { sendResetLink(t, deployment, api, mailServer) }
		}},
		{"a verification link", 24 * time.Hour, of(verificationAttempts), func(t *testing.T) (*servertest.Deployment, func()) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			useMailServer(t, api, admin)
			return deployment, func() { requestLink(t, api, admin) }
		}},
		{"a sent message", 24 * time.Hour, func(t *testing.T, deployment *servertest.Deployment) int {
			_, attempts := savedSends(t, deployment)
			return int(attempts)
		}, func(t *testing.T) (*servertest.Deployment, func()) {
			deployment, send := sends(t)
			return deployment, func() { require.Equal(t, http.StatusCreated, send(0).status) }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an attempt, and a worker.
			deployment, attempt := c.start(t)
			before := c.count(t, deployment)
			attempt()
			require.Equal(t, before+1, c.count(t, deployment))
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker, Settings: map[string]string{"AMPLOP_WORKER_NAME": "cleaner"}})
			deployment.WaitForJobs(t)
			cleanup := func() {
				_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), attemptCleanup)
				require.NoError(t, err)
				deployment.WaitForJobs(t)
			}

			// When the cleanup's schedule fires a second before the hour is
			// over, and when it is.
			deployment.Clock.Advance(c.window + time.Hour - time.Second)
			cleanup()
			kept := c.count(t, deployment)
			deployment.Clock.Advance(time.Second)
			cleanup()

			// Then only the second deletes the attempt.
			assert.Equal(t, before+1, kept)
			assert.Equal(t, before, c.count(t, deployment))
		})
	}
}

// registrations returns a deployment with registration open, and what asks
// once for a link to one email.
func registrations(t *testing.T) (*servertest.Deployment, func()) {
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	openRegistration(t, api, deployment.Admin(t))
	return deployment, func() {
		status, body := sendRequest(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))
		require.Equal(t, http.StatusOK, status, "body: %s", body)
	}
}

// countSkippedRegistrations returns how many registration requests are saved
// that sent nothing, since their email was at its limit.
func countSkippedRegistrations(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	count := 0
	for _, attempt := range registrationAttempts(t, deployment) {
		if attempt.Email == "" {
			count++
		}
	}
	return count
}

// countMailedRegistrations returns how many registration requests are saved
// that sent a link or a notice.
func countMailedRegistrations(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	return len(registrationAttempts(t, deployment)) - countSkippedRegistrations(t, deployment)
}
