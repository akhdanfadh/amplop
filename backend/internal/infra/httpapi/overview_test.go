package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What an area adds on its writes stands in the overview once, as a paragraph
// of its own after the kit's rules on writes and the example of input errors.
func TestDescribeWrites(t *testing.T) {
	// Given
	const rule = "A write that opens the door asks for its key."
	const example = "For example, a door without a number."
	api := New(discard, nil, Options{})

	// When
	api.DescribeWrites(rule)
	api.DescribeInputExample(example)

	// Then a second one is refused, and so is one after the export.
	assert.PanicsWithValue(t, "httpapi: the paragraph on writes was added twice", func() { api.DescribeWrites(rule) })

	exported, err := api.OpenAPI()
	require.NoError(t, err)
	var document struct{ Info struct{ Description string } }
	require.NoError(t, json.Unmarshal(exported, &document))
	assert.Contains(t, document.Info.Description, example+"\n\n"+rule+"\n\n")
	assert.PanicsWithValue(t, "httpapi: the paragraph on writes added after the API was served or exported",
		func() { api.DescribeWrites(rule) })
}
