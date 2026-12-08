package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProblemSchema(t *testing.T) {
	a := New(discard, nil, Services{})
	// Inspect schema members; OpenAPI response examples also use "value".
	doc, err := json.Marshal(a.document().Components.Schemas)
	require.NoError(t, err)
	for _, private := range []string{`"value"`, `"raw"`, `"mapped"`, `"ErrorModel"`} {
		assert.NotContains(t, string(doc), private, "contract contains a private member")
	}

	schema := a.document().Components.Schemas.Map()["Problem"]
	require.NotNil(t, schema, "public problem schema missing")
	assert.ElementsMatch(t, []string{"detail", "status", "title", "type"}, schema.Required)

	errors := schema.Properties["errors"]
	assert.False(t, errors.Nullable)
	require.NotNil(t, errors.MinItems)
	assert.Equal(t, 1, *errors.MinItems)

	response := postTestWrite(discard, &testWrites{}, `{"amount":11.5}`)
	var body any
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	result := &huma.ValidateResult{}
	huma.Validate(a.document().Components.Schemas, schema, huma.NewPathBuffer(nil, 0), huma.ModeReadFromServer, body, result)
	assert.Empty(t, result.Errors, "HTTP response violates exported schema")
}
