package folder

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"uuid"

	"amplop/internal/mail/messagecontent"
)

// testID holds letters, so its upper-case spelling differs, and ends in
// other characters than it starts with.
var testID = uuid.MustParse("0e6f3a52-9c1b-4d7e-8a2f-5b4c3d2e1f0a")

// Content sits at synced/<account>/<the blob ID's last two characters>/<blob
// ID>; moving it would lose what is stored.
func TestContentPath(t *testing.T) {
	name := contentPath(messagecontent.Ref{Account: 42, ID: testID})

	assert.Equal(t, "synced/42/0a/0e6f3a52-9c1b-4d7e-8a2f-5b4c3d2e1f0a", name)
}

func TestParseContentPath(t *testing.T) {
	for _, account := range []int64{1, 11, -5, math.MaxInt64} {
		ref := messagecontent.Ref{Account: account, ID: testID}

		got, ok := parseContentPath(contentPath(ref))

		require.True(t, ok, "account %d", account)
		assert.Equal(t, ref, got)
	}
}

// Only a path amplop writes parses. Any other spelling would give a ref
// whose path differs, so a sweep deleting that ref would leave the file.
func TestParseContentPathForeign(t *testing.T) {
	id := testID.String()
	for _, name := range []string{
		"",
		"notes.txt",
		"synced",
		"synced/1",
		"synced/1/0a",
		"synced/1/" + id,
		"synced/1/0a/",
		"synced/1/0a/not-a-uuid",
		"synced/1/0a/" + strings.ToUpper(id),
		"synced/1/0a/{" + id + "}",
		"synced/1/0a/urn:uuid:" + id,
		"synced/1/0a/" + strings.ReplaceAll(id, "-", ""),
		"synced/1/0a/" + id + "/more",
		"synced/1/0a/" + id + "/",
		"synced/1/0A/" + id,
		"synced/1/0e/" + id,
		"synced/1//" + id,
		"synced//0a/" + id,
		"synced/x/0a/" + id,
		"synced/01/0a/" + id,
		"synced/+1/0a/" + id,
		"synced/-0/0a/" + id,
		"synced/9223372036854775808/0a/" + id,
		"Synced/1/0a/" + id,
		"tmp/1/0a/" + id,
	} {
		_, ok := parseContentPath(name)

		assert.False(t, ok, name)
	}
}
