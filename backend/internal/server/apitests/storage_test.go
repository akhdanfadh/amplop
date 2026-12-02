package apitests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/meilisearch"
	"amplop/internal/s3"
	"amplop/internal/search"
	"amplop/internal/servertest"
)

// Each test gets a search index prefix and a bucket of its own: its bucket
// exists before any worker creates it, another test's prefix and bucket
// differ, prefixes have one length, so none starts another, and the
// indexes under a test's prefix are deleted once the test ends.
func TestOwnIndexesAndBucket(t *testing.T) {
	t.Parallel()
	var app *servertest.App
	other := servertest.Start(t, servertest.Options{})

	t.Run("app", func(t *testing.T) {
		app = servertest.Start(t, servertest.Options{})
		store := s3.New(s3.Settings{
			Endpoint:        app.Config.S3.Endpoint,
			AccessKeyID:     app.Config.S3.AccessKeyID,
			SecretAccessKey: app.Config.S3.SecretAccessKey,
			Bucket:          app.Config.S3.Bucket,
		})
		for _, err := range store.ListOlder(t.Context(), time.Now()) {
			require.NoError(t, err, "the test's bucket does not exist")
		}
		index := meilisearch.New(app.Config.Search.URL, app.Config.Search.Key, app.Config.Search.IndexPrefix)
		require.NoError(t, index.Upsert(t.Context(), []search.Document{{OwnerUserID: 1}}))
		owners, err := index.Owners(t.Context())
		require.NoError(t, err)
		require.Equal(t, []int64{1}, owners)
	})
	index := meilisearch.New(app.Config.Search.URL, app.Config.Search.Key, app.Config.Search.IndexPrefix)
	owners, err := index.Owners(t.Context())
	require.NoError(t, err)

	assert.Empty(t, owners, "the test's indexes outlived it")
	assert.NotEqual(t, other.Config.Search.IndexPrefix, app.Config.Search.IndexPrefix)
	assert.Len(t, app.Config.Search.IndexPrefix, len(other.Config.Search.IndexPrefix))
	assert.NotEqual(t, other.Config.S3.Bucket, app.Config.S3.Bucket)
}
