package apitests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/server/servertest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// Each deployment gets a search index prefix and a bucket of its own,
// which its copies use: its bucket exists before any worker creates it,
// another deployment's prefix and bucket differ, prefixes have one length,
// so none starts another, and the indexes under a deployment's prefix are
// deleted once its test ends.
func TestOwnIndexesAndBucket(t *testing.T) {
	t.Parallel()
	var api *servertest.Copy
	other := servertest.NewDeployment(t, servertest.Options{}).StartCopy(t, servertest.CopyOptions{})

	t.Run("deployment", func(t *testing.T) {
		api = servertest.NewDeployment(t, servertest.Options{}).StartCopy(t, servertest.CopyOptions{})
		store := contentStore(api)
		for _, err := range store.ListOlder(t.Context(), microtime.Now()) {
			require.NoError(t, err, "the test's bucket does not exist")
		}
		index := meilisearch.New(api.Config.Search.URL, api.Config.Search.Key.Reveal(), api.Config.Search.IndexPrefix)
		require.NoError(t, index.Upsert(t.Context(), []search.Document{{OwnerUserID: memberid.From(1)}}))
		owners, err := index.Owners(t.Context())
		require.NoError(t, err)
		require.Equal(t, []memberid.ID{memberid.From(1)}, owners)
	})
	index := meilisearch.New(api.Config.Search.URL, api.Config.Search.Key.Reveal(), api.Config.Search.IndexPrefix)
	owners, err := index.Owners(t.Context())
	require.NoError(t, err)

	assert.Empty(t, owners, "the test's indexes outlived it")
	assert.NotEqual(t, other.Config.Search.IndexPrefix, api.Config.Search.IndexPrefix)
	assert.Len(t, api.Config.Search.IndexPrefix, len(other.Config.Search.IndexPrefix))
	assert.NotEqual(t, other.Config.S3.Bucket, api.Config.S3.Bucket)
}
