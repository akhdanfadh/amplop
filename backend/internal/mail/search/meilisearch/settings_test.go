package meilisearch

import (
	"testing"

	meili "github.com/meilisearch/meilisearch-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/memberid"
)

// [Index.Prepare] applies the index's settings to a member's index that has
// others, and applying them again changes nothing. It keeps the documents.
func TestPrepare(t *testing.T) {
	// Given a member's index with settings that are neither amplop's nor
	// Meilisearch's defaults, which would hide one amplop does not send.
	index := newIndex(t)
	seed(t, index, owner, map[string]any{"id": "m1"})
	other, err := member(index, owner).UpdateSettings(t.Context(), &meili.Settings{
		Pagination: &meili.Pagination{MaxTotalHits: 5000},
		TypoTolerance: &meili.TypoTolerance{
			Enabled:             new(false),
			MinWordSizeForTypos: &meili.MinWordSizeForTypos{OneTypo: 3, TwoTypos: 4},
		},
	})
	require.NoError(t, index.wait(t.Context(), "set other values", other, err))

	// When the settings are applied twice.
	require.NoError(t, index.Prepare(t.Context()))
	require.NoError(t, index.Prepare(t.Context()))

	// Then the index has them, and still the document.
	assertSettings(t, index, owner)
	var kept map[string]any
	require.NoError(t, member(index, owner).GetDocument(t.Context(), "m1", nil, &kept))
}

// [Index.Prepare] reaches every member's index, past the first page of
// Meilisearch's list of indexes.
func TestPrepareEveryMember(t *testing.T) {
	index := newIndex(t)
	index.listLimit = 2
	owners := []memberid.ID{memberid.From(1), memberid.From(2), memberid.From(3)}
	for _, o := range owners {
		seed(t, index, o, map[string]any{"id": "m1"})
	}

	require.NoError(t, index.Prepare(t.Context()))

	for _, o := range owners {
		assertSettings(t, index, o)
	}
}

// A settings task that Meilisearch accepts and then fails is an error,
// which keeps out the task's message, since it can quote a document.
func TestPrepareFailedTask(t *testing.T) {
	// Given a document whose _geo field Meilisearch can read only once _geo
	// is filterable, and settings that make it so.
	index := newIndex(t)
	seed(t, index, owner, map[string]any{"id": "g1", "_geo": map[string]any{"lat": "not-a-number", "lng": "x"}})
	index.settings.FilterableAttributes = append(index.settings.FilterableAttributes, "_geo")

	// When the settings are applied.
	err := index.Prepare(t.Context())

	// Then the task's failure is the error.
	require.ErrorContains(t, err, "failed: invalid_document_geo_field")
	assert.NotContains(t, err.Error(), "not-a-number")
}

// Without an index prefix, [Index.Prepare] and [Index.Owners] refuse before
// they list the server's indexes: every index would count as a member's,
// another application's too.
func TestNoPrefix(t *testing.T) {
	index := New(Settings{URL: address, Key: masterKey})

	prepareErr := index.Prepare(t.Context())
	_, ownersErr := index.Owners(t.Context())

	require.ErrorIs(t, prepareErr, errNoPrefix)
	require.ErrorIs(t, ownersErr, errNoPrefix)
}
