package mailapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The contract names the places a change takes, so a client learns which
// views a change can name, e.g. which lists a move can leave, from it.
func TestChangePlaceSchema(t *testing.T) {
	doc := document(t, newAPI(discard, nil, Services{}))

	place := doc.Components.Schemas.Map()[changePlaceSchemaName]
	add := doc.Components.Schemas.Map()["ConversationChange"].Properties["add"]

	require.NotNil(t, place)
	require.Len(t, place.AnyOf, 2)
	assert.Equal(t, []any{"inbox", "spam", "trash"}, place.AnyOf[0].Enum)
	assert.Equal(t, "uuid", place.AnyOf[1].Format)
	assert.Equal(t, "#/components/schemas/"+changePlaceSchemaName, add.Items.Ref)
}
