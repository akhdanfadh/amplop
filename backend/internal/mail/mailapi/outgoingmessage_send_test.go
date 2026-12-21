package mailapi

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The contract's pattern accepts exactly what the handler parses, so a client
// that checks the contract sends no key the server refuses.
func TestIdempotencyKeyPattern(t *testing.T) {
	doc := document(t, newAPI(discard, nil, Services{}))
	var pattern *regexp.Regexp
	for _, param := range doc.Paths[outgoingMessagesPath].Post.Parameters {
		if param.Name == "Idempotency-Key" {
			pattern = regexp.MustCompile(param.Schema.Pattern)
		}
	}
	require.NotNil(t, pattern)
	key := "0a1b2c3d-0000-4000-8000-0000000000aa"
	for _, value := range []string{key, `"` + key + `"`, strings.ToUpper(key),
		`"` + key, key + `"`, `""` + key + `""`, "{" + key + "}", " " + key, strings.ReplaceAll(key, "-", "")} {
		_, err := parseIdempotencyKey(value)
		assert.Equal(t, err == nil, pattern.MatchString(value), value)
	}
}
