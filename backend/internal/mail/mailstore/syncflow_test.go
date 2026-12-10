package mailstore

import (
	"net/http"
	"testing"
	"uuid"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

const (
	flowClientID = "amplop-test.apps.googleusercontent.com"
	flowSecret   = "test-secret"
	flowRedirect = "http://localhost:5173/api/v0/connected-accounts/google/callback"
)

// connectFlowTest is the whole flow and the token access after it:
// PostgreSQL, the Google emulator with alex and blair, and a member signed
// in.
//
// newConnectFlowTest seeds the emulator with messages and labels, e.g. for
// a full sync after connecting.
type connectFlowTest struct {
	connectedAccountsTest
	emulator *googleemulator.Emulator
	google   *google.Client
	// access is the connected account service the features take their
	// tokens from, which runs the connect flow too.
	access  *connectedaccount.Service
	session uuid.UUID
}

func newConnectFlowTest(t *testing.T, labels []googleemulator.Label, messages ...googleemulator.Message) connectFlowTest {
	t.Helper()
	c := newConnectedAccountsTest(t)
	emulator := googleemulator.Start(t, googleemulator.Seed{
		Users: []googleemulator.User{
			{Email: alexIdentity.Email, Name: "Alex Rivera", UID: alexIdentity.Subject},
			{Email: blairIdentity.Email, Name: "Blair Chen", UID: blairIdentity.Subject},
		},
		Clients:  []googleemulator.Client{{ID: flowClientID, Secret: flowSecret, RedirectURIs: []string{flowRedirect}}},
		Labels:   labels,
		Messages: messages,
	})
	client := google.New(google.Settings{
		ClientID: flowClientID, ClientSecret: flowSecret, RedirectURL: flowRedirect, BaseURL: emulator.BaseURL,
	}, microtime.Now)
	return connectFlowTest{
		connectedAccountsTest: c,
		emulator:              emulator,
		google:                client,
		access:                connectedaccount.New(c.db, c.ring, client, microtime.Now),
		session:               insertConnectingSession(t, c.conn, c.member),
	}
}

// consent starts the flow for accountID, agrees on the emulator's consent
// page as email, and finishes with what it sends back.
func (f connectFlowTest) consent(t *testing.T, accountID int64, email string) (connectedaccount.Account, error) {
	t.Helper()
	page, err := f.access.Start(t.Context(), memberid.From(f.member), f.session, accountID)
	require.NoError(t, err)
	back := f.emulator.Consent(t, page, email).Query()
	return f.access.Finish(t.Context(), memberid.From(f.member), f.session, connectedaccount.Callback{
		State: sensitive.NewText(back.Get("state")), Code: sensitive.NewText(back.Get("code")), Error: back.Get("error"),
	})
}

// runFullSync runs every step of accountID's full sync in order, as the
// workflow does.
func runFullSync(t *testing.T, s *mailsync.Service, accountID int64) {
	t.Helper()
	ctx := t.Context()
	run, err := s.StartFullSync(ctx, accountID)
	require.NoError(t, err)
	token := ""
	for {
		token, err = s.CopyPage(ctx, accountID, run, token)
		require.NoError(t, err)
		if token == "" {
			break
		}
	}
	for more := true; more; {
		more, err = s.DeleteEarlier(ctx, accountID, run)
		require.NoError(t, err)
	}
	require.NoError(t, s.FinishFullSync(ctx, accountID, run))
}

// runPoll plans accountID's sync, which must be a poll, and runs every page
// of it, each read once and applied part by part, as the workflow does.
func runPoll(t *testing.T, p *mailsync.Service, accountID int64) {
	t.Helper()
	plan, err := p.Plan(t.Context(), accountID)
	require.NoError(t, err)
	require.Equal(t, mailsync.KindPoll, plan.Kind)
	token := ""
	for {
		page, err := p.ReadChanges(t.Context(), accountID, plan.Position, token)
		require.NoError(t, err)
		for part, more := 0, true; more; part++ {
			more, err = p.ApplyChanges(t.Context(), accountID, mailsync.PollFrom{Scope: mailsync.PollComplete, Position: plan.Position}, token, page, part)
			require.NoError(t, err)
		}
		if page.NextPageToken == "" {
			return
		}
		token = page.NextPageToken
	}
}

// gmailAt returns a Gmail client for accountID at the emulator, as the
// member's own mail app would act on the account.
func (f connectFlowTest) gmailAt(t *testing.T, accountID int64) *gmail.Service {
	t.Helper()
	token, err := f.access.Token(t.Context(), accountID)
	require.NoError(t, err)
	authorized := &http.Client{Transport: &oauth2.Transport{
		Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token.Reveal()}),
	}}
	endpoint := f.emulator.BaseURL.Scheme + "://" + f.emulator.BaseURL.Host + "/"
	service, err := gmail.NewService(t.Context(), option.WithHTTPClient(authorized), option.WithEndpoint(endpoint))
	require.NoError(t, err)
	return service
}
