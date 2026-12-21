package apitests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/server/servertest"
)

// A request registration cannot answer as asked is refused with its
// reason.
func TestRegistrationRequestRefused(t *testing.T) {
	t.Parallel()

	// A saved system email password that no longer decrypts fails the
	// request as a server error after its link is saved, sends nothing,
	// and pauses registration, so the next request is refused. When the
	// pause itself is refused, the logged cause names it.
	for _, c := range []struct {
		name        string
		refuseClear bool
	}{
		{"unreadable password", false},
		{"unreadable password, pause refused", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
			status, body := saveSystemEmail(t, api, admin, signInSettings(mailServer.Start(t)))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			_, err := deployment.DB.Exec(t.Context(), "UPDATE system_email SET password_key_id = '9'")
			require.NoError(t, err)
			markTested(t, deployment)
			resp := put(t, admin, api.URL.JoinPath(registrationSettingsPath).String(), `{"open":true}`)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			if c.refuseClear {
				_, err = deployment.DB.Exec(t.Context(), `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
				$$ BEGIN RAISE EXCEPTION 'tested time write refused'; END $$;
				CREATE TRIGGER refuse_write BEFORE UPDATE ON system_email FOR EACH ROW EXECUTE FUNCTION refuse_write()`)
				require.NoError(t, err)
			}

			status, body = sendRequest(t, deployment.Client, servertest.ExpectStatus(linkRequest(t, api, "visitor@example.org"), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.Empty(t, mailServer.Messages())
			assert.Equal(t, 1, registrationLinkCount(t, deployment))
			settings := readRegistration(t, api, admin)
			if c.refuseClear {
				assert.Contains(t, deployment.Logs(), "tested time write refused")
				assert.Equal(t, "open", settings.Status)
				return
			}
			assert.Equal(t, "paused", settings.Status)
			assert.False(t, settings.SystemEmailTested)

			status, body = sendRequest(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))

			require.Equal(t, http.StatusConflict, status, "body: %s", body)
			problemType, _ := problemOf(t, body)
			assert.Equal(t, registrationClosedType, problemType)
			assert.Equal(t, 1, registrationLinkCount(t, deployment))
		})
	}
}
