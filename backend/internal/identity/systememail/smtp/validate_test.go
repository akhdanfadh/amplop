package smtp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// Input that would change the SMTP commands, or cannot be dialed, is refused
// before connecting, and is not reported as the server's refusal.
func TestSendUnsafeInput(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*systememail.Server, *sensitive.Text, *systememail.Message)
	}{
		{"recipient", func(_ *systememail.Server, _ *sensitive.Text, m *systememail.Message) {
			m.To = "admin@example.org>\r\nRCPT TO:<victim@example.net"
		}},
		{"sender", func(_ *systememail.Server, _ *sensitive.Text, m *systememail.Message) {
			m.FromAddress = "amplop@example.com\n"
		}},
		{"username", func(s *systememail.Server, _ *sensitive.Text, _ *systememail.Message) { s.Username = "amplop\x00admin" }},
		{"password", func(_ *systememail.Server, p *sensitive.Text, _ *systememail.Message) {
			*p = sensitive.NewText("app\x00password")
		}},
		{"ESMTP parameter", func(_ *systememail.Server, _ *sensitive.Text, m *systememail.Message) {
			m.To = "admin@example.org> NOTIFY=SUCCESS"
		}},
		{"port", func(s *systememail.Server, _ *sensitive.Text, _ *systememail.Message) { s.Port = 0 }},
		{"security", func(s *systememail.Server, _ *sensitive.Text, _ *systememail.Message) { s.Security = "ssl" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := &smtptest.Server{Security: systememail.SecurityTLS}
			server, password, message := fake.Start(t), sensitive.NewText(testPassword), testMessage()
			c.change(&server, &password, &message)

			err := (&Sender{timeout: testTimeout, hello: testHello, now: microtime.Now, dial: plainDial}).Send(t.Context(), server, password, message)
			require.ErrorIs(t, err, errUnsafeInput)

			var failed *systememail.SendError
			assert.NotErrorAs(t, err, &failed)
			assert.Empty(t, fake.Messages())
		})
	}
}
