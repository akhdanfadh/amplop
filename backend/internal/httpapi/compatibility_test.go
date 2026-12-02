package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The comparison with the last release (scripts/check-api.sh) reports
// nothing for a removal after a past x-sunset date or from an operation
// marked x-stability-level draft or alpha, so the contract carries neither
// extension.
func TestCompatibilityBlindSpots(t *testing.T) {
	doc := New(discard, Services{}).api.OpenAPI()
	exported, err := json.Marshal(doc)
	require.NoError(t, err)
	var contract any
	require.NoError(t, json.Unmarshal(exported, &contract))
	var walk func(node any)
	walk = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			for key, value := range node {
				assert.NotContains(t, []string{"x-sunset", "x-stability-level"}, key)
				walk(value)
			}
		case []any:
			for _, value := range node {
				walk(value)
			}
		}
	}
	walk(contract)
}
