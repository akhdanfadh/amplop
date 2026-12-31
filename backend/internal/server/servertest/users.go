package servertest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/quotedprintable"
	"net/http"
	"net/http/cookiejar"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5"
	"github.com/jonboulle/clockwork"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/config"
	"amplop/internal/infra/logging"
	"amplop/internal/infra/postgres/postgrestest"
)

// The accounts in the "with users" template.
const (
	AdminEmail     = "admin@example.com"
	AdminPassword  = "the administrator's test password"
	MemberEmail    = "member@example.com"
	MemberPassword = "the member's test password"
)

// sessionCookie names the cookie that carries a session.
const sessionCookie = "__Host-amplop-session"

// users is the "with users" template and what its making left the kit.
type users struct {
	template postgrestest.Template
	// The session cookies' values: the administrator's after finishing
	// two-factor enrollment, the member's after signing in.
	adminSession, memberSession string
	// adminSecret is the administrator's authenticator secret.
	adminSecret string
}

// withUsers returns the "with users" template, made on first use: an
// administrator with two-factor authentication and a member, each signed
// in, all through the API, as members and administrators make them.
var withUsers = sync.OnceValues(makeUsers)

// Admin returns a client signed in as the administrator, [AdminEmail], with
// two-factor authentication on, whose session the template made, on every
// copy. It fails the test if the deployment started from an empty
// database. The sessions list holds the template's sessions. Make it as
// [NewClient] says.
func (d *Deployment) Admin(t testing.TB) *http.Client {
	t.Helper()
	return d.signedIn(t, func(u *users) string { return u.adminSession })
}

// Member returns a client signed in as the member, [MemberEmail], whose
// session the template made, on every copy. It fails the test as
// [Deployment.Admin] does. Make it as [NewClient] says.
func (d *Deployment) Member(t testing.TB) *http.Client {
	t.Helper()
	return d.signedIn(t, func(u *users) string { return u.memberSession })
}

// AdminCode returns the administrator's authenticator code at the test
// clock's time. amplop takes one code once, so a second sign-in with a
// code needs the clock moved 30 seconds on. It fails the test as
// [Deployment.Admin] does.
func (d *Deployment) AdminCode(t testing.TB) string {
	t.Helper()
	require.False(t, d.empty, "the deployment started from an empty database, with no administrator")
	u, err := withUsers()
	require.NoError(t, err)
	return d.AuthenticatorCode(t, u.adminSecret)
}

// AuthenticatorCode returns the code an authenticator with secret, as
// Start Two-Factor Enrollment answers it, shows at the test clock's time.
// amplop takes one code once, so a second use needs the clock moved 30
// seconds on. It fails the test if secret is not one.
func (d *Deployment) AuthenticatorCode(t testing.TB, secret string) string {
	t.Helper()
	code, err := authenticatorCode(secret, d.Clock.Now())
	require.NoError(t, err)
	return code
}

// signedIn returns a client sending every copy the session cookie session
// picks from the template.
func (d *Deployment) signedIn(t testing.TB, session func(*users) string) *http.Client {
	t.Helper()
	require.False(t, d.empty, "the deployment started from an empty database, with no accounts")
	u, err := withUsers()
	require.NoError(t, err)
	client := NewClient(t)
	// Every copy listens on the loopback address, and a cookie is sent to
	// a host on every port.
	client.Jar.SetCookies(&url.URL{Scheme: "http", Host: loopback}, []*http.Cookie{{Name: sessionCookie, Value: session(u), Path: "/", Secure: true, HttpOnly: true}})
	return client
}

// authenticatorCode returns the code an authenticator with secret shows at
// now, with amplop's settings: 30-second steps, six digits, SHA-1.
func authenticatorCode(secret string, now time.Time) (string, error) {
	return totp.GenerateCodeCustom(secret, now, totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
}

// makeUsers makes the "with users" template. Its server's clock stands a
// minute before the tests' start, so the administrator's next code is
// one amplop has not taken yet. Its jobs run to their end before it is
// closed. It returns the first error, with the server's log.
func makeUsers() (*users, error) {
	logs := gatedio.NewByteBuffer()
	u := &users{}
	template, err := postgrestest.NewTemplate(context.Background(), func(dbURL string) error {
		return fillUsers(dbURL, logs, u)
	})
	if err != nil {
		return nil, fmt.Errorf("%w\nserver log:\n%s", err, logs.String())
	}
	u.template = template
	return u, nil
}

// fillUsers makes the accounts through an API copy on the database at
// dbURL, logging to logs, and saves what the tests need in u.
func fillUsers(dbURL string, logs io.Writer, u *users) (err error) {
	setupToken := strings.Repeat("t", 32)
	contentFolder, err := os.MkdirTemp("", "amplop-template-content-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(contentFolder)) }()
	prefix, deleteIndexes, err := newIndexPrefix()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, deleteIndexes()) }()
	cfg, err := copyConfig(dbURL, nil, prefix, contentFolder, map[string]string{"AMPLOP_SETUP_TOKEN": setupToken})
	if err != nil {
		return err
	}
	clock := clockwork.NewFakeClockAt(programTime().Add(-time.Minute))
	logger := logging.New(logs)
	api, err := startTemplateProcess(API, cfg, clock.Now, logger)
	if err != nil {
		return err
	}
	defer api.relay.Stop()
	defer func() { err = errors.Join(err, api.stop()) }()
	site := api.url
	checks := &collected{}
	admin, member := templateClient(checks), templateClient(checks)
	defer admin.CloseIdleConnections()
	defer member.CloseIdleConnections()
	call := func(client *http.Client, method, path string, body, out any, want int) error {
		return send(client, site.JoinPath(path).String(), method, body, out, want)
	}

	// Set up the administrator.
	err = call(admin, http.MethodPost, "/api/v0/setup", map[string]string{"token": setupToken, "email": AdminEmail, "password": AdminPassword}, nil, http.StatusCreated)
	if err != nil {
		return err
	}

	// Turn on two-factor authentication.
	var started struct{ Data struct{ Secret string } }
	if err := call(admin, http.MethodPost, "/api/v0/totp", map[string]string{"currentPassword": AdminPassword}, &started, http.StatusCreated); err != nil {
		return err
	}
	u.adminSecret = started.Data.Secret
	code, err := authenticatorCode(u.adminSecret, clock.Now())
	if err != nil {
		return err
	}
	var waiting struct{ Data struct{ Token string } }
	if err := call(admin, http.MethodPost, "/api/v0/totp/enrollment/code", map[string]string{"code": code}, &waiting, http.StatusOK); err != nil {
		return err
	}
	if err := call(admin, http.MethodPost, "/api/v0/totp/enrollment/finish", map[string]string{"token": waiting.Data.Token}, nil, http.StatusOK); err != nil {
		return err
	}

	// 1. Set up system email on a mail server of the template's own, and
	// test it, before registration opens: it opens only with tested
	// settings.
	mailServer := &smtptest.Server{Security: systememail.SecurityNone}
	smtp, stopSMTP, err := mailServer.Serve()
	if err != nil {
		return err
	}
	defer stopSMTP()
	settings := map[string]any{"host": smtp.Host, "port": smtp.Port, "security": "none", "fromAddress": "amplop@example.com", "fromName": "amplop", "currentPassword": AdminPassword}
	if err := call(admin, http.MethodPut, "/api/v0/system-email", settings, nil, http.StatusOK); err != nil {
		return err
	}
	var tested struct{ Data struct{ Status string } }
	if err := call(admin, http.MethodPost, "/api/v0/system-email/test-message", map[string]string{"recipient": AdminEmail}, &tested, http.StatusOK); err != nil {
		return err
	}
	if tested.Data.Status != "accepted" {
		return fmt.Errorf("the template's test message was not accepted: %s", tested.Data.Status)
	}

	// Register the member while registration is open, then close it, as
	// it starts.
	open := func(open bool) error {
		return call(admin, http.MethodPut, "/api/v0/registration/settings", map[string]any{"open": open, "currentPassword": AdminPassword}, nil, http.StatusOK)
	}
	if err := open(true); err != nil {
		return err
	}
	if err := call(member, http.MethodPost, "/api/v0/registration/links", map[string]string{"email": MemberEmail}, nil, http.StatusOK); err != nil {
		return err
	}
	secret, err := registrationSecret(mailServer.Messages())
	if err != nil {
		return err
	}
	redeem := map[string]string{"secret": secret, "email": MemberEmail, "password": MemberPassword}
	if err := call(member, http.MethodPost, "/api/v0/registration/links/redeem", redeem, nil, http.StatusCreated); err != nil {
		return err
	}
	if err := open(false); err != nil {
		return err
	}

	// 2. Delete the system email settings once the member has registered,
	// which needs them saved and tested. The template's mail server stops when
	// the template is made, so settings left naming it would be replaced by a
	// test's first save, whose change notice would then fail. Delete the
	// counted test message too, so that no test starts with one.
	db, err := pgx.Connect(context.Background(), dbURL)
	if err != nil {
		return err
	}
	_, err = db.Exec(context.Background(), "DELETE FROM system_email; DELETE FROM transient.attempts WHERE limit_name = 'test-message'")
	if err := errors.Join(err, db.Close(context.Background())); err != nil {
		return err
	}

	// Sign the member in.
	if err := call(member, http.MethodPost, "/api/v0/sessions", map[string]string{"email": MemberEmail, "password": MemberPassword}, nil, http.StatusCreated); err != nil {
		return err
	}

	// Run the jobs the requests saved to their end, on a worker that saves
	// the queues with the tests' poll interval.
	client, err := newJobsClient(dbURL)
	if err != nil {
		return err
	}
	defer dbosShutdown(client)
	worker, err := startTemplateProcess(Worker, cfg, clock.Now, logger)
	if err != nil {
		return err
	}
	defer worker.relay.Stop()
	// The copy stops in the deferred call above, once the sessions are read.
	jobsErr := waitForJobs(client.DBOS(), jobsWait)
	if err := errors.Join(jobsErr, failedRuns(client.DBOS()), worker.stop(), checks.err()); err != nil {
		return err
	}

	// Keep the sessions.
	if u.adminSession, err = cookieValue(admin, site); err != nil {
		return err
	}
	u.memberSession, err = cookieValue(member, site)
	return err
}

// startTemplateProcess starts a run of role with cfg, now, and logger, and
// waits until it is ready. It returns the run, or an error if it cannot
// start or stops before it is ready.
func startTemplateProcess(role Role, cfg config.Config, now func() time.Time, logger *slog.Logger) (*process, error) {
	p, err := newProcess(role, cfg)
	if err != nil {
		return nil, err
	}
	p.start(now, logger)
	if err := p.waitReady(); err != nil {
		p.relay.Stop()
		return nil, errors.Join(err, p.stop())
	}
	return p, nil
}

// templateClient returns a client as [NewClient] builds it, whose spec
// check failures checks collects.
func templateClient(checks *collected) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Jar:           jar,
		Transport:     specCheck{report: checks, next: browserFetch{next: newTransport()}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// send sends method to target with body as JSON, decodes the answer's JSON
// into out unless it is nil, and returns an error if the status is not
// want.
func send(client *http.Client, target, method string, body, out any, want int) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(method, target, bytes.NewReader(data))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != want {
		return fmt.Errorf("%s %s answered %d, not %d: %s", method, request.URL.Path, resp.StatusCode, want, answer)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer, out)
}

// registrationSecret returns the secret in the registration link of the
// last message in messages, which follows # in the link.
func registrationSecret(messages []smtptest.Message) (string, error) {
	if len(messages) == 0 {
		return "", errors.New("the template's mail server got no registration link")
	}
	message, err := mail.ReadMessage(bytes.NewReader(messages[len(messages)-1].Data))
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(quotedprintable.NewReader(message.Body))
	if err != nil {
		return "", err
	}
	_, after, found := strings.Cut(string(body), "/register/complete#secret=")
	if !found {
		return "", fmt.Errorf("the registration message has no link: %s", body)
	}
	secret, _, _ := strings.Cut(after, "\n")
	return strings.TrimSpace(secret), nil
}

// cookieValue returns the session cookie client's jar holds for site.
func cookieValue(client *http.Client, site *url.URL) (string, error) {
	for _, cookie := range client.Jar.Cookies(site) {
		if cookie.Name == sessionCookie {
			return cookie.Value, nil
		}
	}
	return "", errors.New("no session cookie was set")
}

// collected gathers the failures of spec checks run outside a test.
type collected struct {
	mu   sync.Mutex
	errs []error
}

func (c *collected) Helper() {}

func (c *collected) Errorf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.errs = append(c.errs, fmt.Errorf(format, args...))
}

// err returns every failure gathered, joined, or nil.
func (c *collected) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return errors.Join(c.errs...)
}
