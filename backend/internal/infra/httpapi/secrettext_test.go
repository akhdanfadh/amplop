package httpapi

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A [SecretText] field and a string field with the same tags have the same
// schema, so typing a field as a secret leaves the contract as it was.
func TestSecretTextSchema(t *testing.T) {
	type secretBody struct {
		Password SecretText `json:"password,omitempty" writeOnly:"true" minLength:"8" maxLength:"255" doc:"The account's password."`
	}
	type stringBody struct {
		Password string `json:"password,omitempty" writeOnly:"true" minLength:"8" maxLength:"255" doc:"The account's password."`
	}
	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)

	secret, err := json.Marshal(registry.Schema(reflect.TypeFor[secretBody](), false, ""))
	require.NoError(t, err)
	plain, err := json.Marshal(registry.Schema(reflect.TypeFor[stringBody](), false, ""))
	require.NoError(t, err)

	assert.JSONEq(t, string(plain), string(secret))
}

// A JSON string becomes the Text, null leaves it as it was, and any other
// JSON value is refused.
func TestSecretTextUnmarshal(t *testing.T) {
	for _, c := range []struct {
		name, body, want string
	}{
		{"string", `"app password"`, "app password"},
		{"empty string", `""`, ""},
		{"escaped string", `"a\"bé"`, `a"bé`},
	} {
		t.Run(c.name, func(t *testing.T) {
			var secret SecretText

			err := json.Unmarshal([]byte(c.body), &secret)
			require.NoError(t, err)

			assert.Equal(t, c.want, secret.Reveal())
		})
	}
	t.Run("null", func(t *testing.T) {
		var secret SecretText
		require.NoError(t, json.Unmarshal([]byte(`"app password"`), &secret))

		err := json.Unmarshal([]byte(`null`), &secret)
		require.NoError(t, err)

		assert.Equal(t, "app password", secret.Reveal())
	})
	for _, body := range []string{`42`, `true`, `["app password"]`, `{"value":"app password"}`} {
		t.Run(body, func(t *testing.T) {
			var secret SecretText

			err := json.Unmarshal([]byte(body), &secret)
			require.Error(t, err)

			assert.True(t, secret.IsZero())
		})
	}
}

// A SecretText prints no character of its text with fmt, and JSON refuses
// to encode it.
func TestSecretTextPrint(t *testing.T) {
	const text = "app password"
	var secret SecretText
	require.NoError(t, json.Unmarshal([]byte(`"`+text+`"`), &secret))

	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		assert.NotContains(t, fmt.Sprintf(verb, secret), "app", verb)
		assert.NotContains(t, fmt.Sprintf(verb, struct{ Password SecretText }{secret}), "app", "in a struct: "+verb)
	}
	encoded, err := json.Marshal(struct{ Password SecretText }{secret})
	require.Error(t, err)
	assert.Empty(t, encoded)
}
