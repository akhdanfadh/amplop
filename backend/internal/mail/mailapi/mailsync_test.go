package mailapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The contract allows a null failure, which every healthy account sends.
func TestAccountSyncSchema(t *testing.T) {
	doc := document(t, newAPI())

	failure := doc.Components.Schemas.Map()["AccountSync"].Properties["failure"]

	assert.Equal(t, []any{"provider", "token-unreadable", "internal", nil}, failure.Enum)
}
