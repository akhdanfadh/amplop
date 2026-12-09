package systememail

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/util/sensitive"
)

// inputWithSignIn is a typical provider's settings with a username and password.
func inputWithSignIn() Input {
	return Input{
		Server: Server{
			Host:     "smtp.example.com",
			Port:     587,
			Security: SecuritySTARTTLS,
			Username: "amplop@example.com",
		},
		Password:    sensitive.NewText("app password"),
		FromAddress: "amplop@example.com",
		FromName:    "amplop",
	}
}

// The owner keeps its parts apart, so moving text between them changes it,
// and its text stays as stored passwords were sealed for.
func TestSystemEmailPasswordOwner(t *testing.T) {
	// A changed text makes every stored password unreadable.
	assert.Equal(t, `system-email:"smtp.example.com":587:"amplop@example.com"`,
		passwordOwner(Server{Host: "smtp.example.com", Port: 587, Security: SecuritySTARTTLS, Username: "amplop@example.com"}))
	assert.NotEqual(t, passwordOwner(Server{Host: "a:1", Port: 2, Username: "b"}), passwordOwner(Server{Host: "a", Port: 1, Username: `2:"b`}))
	assert.NotEqual(t, passwordOwner(Server{Host: "smtp.example.com", Port: 587, Username: "a"}), passwordOwner(Server{Host: "smtp.example.com", Port: 465, Username: "a"}))
}

// Each rule that needs no saved state refuses its input with its own error,
// and input within every rule passes.
func TestSystemEmailValidateInput(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*Input)
		want   error
	}{
		{"sign-in with STARTTLS", func(*Input) {}, nil},
		{"sign-in with TLS", func(in *Input) { in.Security = SecurityTLS }, nil},
		{"no sign-in without TLS", func(in *Input) { in.Security, in.Username, in.Password = SecurityNone, "", sensitive.Text{} }, nil},
		{"lowest port", func(in *Input) { in.Port = 1 }, nil},
		{"highest port", func(in *Input) { in.Port = 65535 }, nil},
		{"port zero", func(in *Input) { in.Port = 0 }, errPort},
		{"port too large", func(in *Input) { in.Port = 65536 }, errPort},
		// The store saves the port as an int32, where this would read as 1.
		{"port wrapping past int32", func(in *Input) { in.Port = 1<<32 + 1 }, errPort},
		{"unknown security", func(in *Input) { in.Security = "ssl" }, errSecurity},
		{"no security", func(in *Input) { in.Security = "" }, errSecurity},
		{"username without TLS", func(in *Input) { in.Security = SecurityNone }, ErrCleartextUsername},
		{"control in host", func(in *Input) { in.Host = "smtp.example.com\r\nRCPT TO:<x@example.net>" }, ErrInvalidHost},
		{"control in username", func(in *Input) { in.Username = "amplop\x00admin" }, ErrInvalidUsername},
		{"control in password", func(in *Input) { in.Password = sensitive.NewText("app\x00password") }, ErrInvalidPassword},
		{"password of 255 bytes", func(in *Input) { in.Password = sensitive.NewText(strings.Repeat("é", 127) + "a") }, nil},
		{"password of 256 bytes", func(in *Input) { in.Password = sensitive.NewText(strings.Repeat("é", 128)) }, ErrInvalidPassword},
		{"control in from name", func(in *Input) { in.FromName = "amplop\u0085" }, ErrInvalidFromName},
		{"password without username", func(in *Input) { in.Username = "" }, ErrPasswordWithoutUsername},
	} {
		t.Run(c.name, func(t *testing.T) {
			input := inputWithSignIn()
			c.change(&input)

			err := validateInput(input)

			assert.Equal(t, c.want, err)
		})
	}
}
