package apitests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search"
	"amplop/internal/server/servertest"
	"amplop/internal/util/memberid"
)

// Each deployment gets a search index prefix and a content folder of its
// own, which its copies use: another deployment's prefix and folder differ,
// prefixes have one length, so none starts another, and the indexes under a
// deployment's prefix are deleted once its test ends.
func TestOwnIndexesAndFolder(t *testing.T) {
	t.Parallel()
	var api *servertest.Copy
	other := servertest.NewDeployment(t, servertest.Options{}).StartCopy(t, servertest.CopyOptions{})

	t.Run("deployment", func(t *testing.T) {
		api = servertest.NewDeployment(t, servertest.Options{}).StartCopy(t, servertest.CopyOptions{})
		index := searchIndex(api)
		require.NoError(t, index.Upsert(t.Context(), memberid.From(1), documentsOf(search.Document{})))
		owners, err := index.Owners(t.Context())
		require.NoError(t, err)
		require.Equal(t, []memberid.ID{memberid.From(1)}, owners)
	})
	index := searchIndex(api)
	owners, err := index.Owners(t.Context())
	require.NoError(t, err)

	assert.Empty(t, owners, "the test's indexes outlived it")
	assert.NotEqual(t, other.Config.Search.IndexPrefix, api.Config.Search.IndexPrefix)
	assert.Len(t, api.Config.Search.IndexPrefix, len(other.Config.Search.IndexPrefix))
	assert.NotEqual(t, other.Config.ContentFolder, api.Config.ContentFolder)
}
