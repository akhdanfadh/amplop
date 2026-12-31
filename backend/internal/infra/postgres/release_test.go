package postgres

import (
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The facts a release's commit sets reach the program that runs, and can be
// true. A database keeps the previous release's number for good, and one above
// this release's own newest migration would keep this release out of every
// database it updates.
func TestReleaseFacts(t *testing.T) {
	// Given this build's newest migration.
	newest := newestOf(t, thisProgram)

	// Then the program that runs knows the facts.
	assert.Equal(t, previousRelease, thisProgram.previous)
	assert.Equal(t, installFirst, thisProgram.installFirst)

	// And the release before this one has no later migration, and a name
	// for a refusal to print unless none came before.
	assert.LessOrEqual(t, previousRelease.newestMigration, newest)
	assert.Equal(t, previousRelease.newestMigration == 0, previousRelease.name == "", "a previous release has a name and a number, or neither")

	// And those to install first are named, oldest first, up to it, each with
	// a migration of its own: the check sees only the numbers, so it would
	// pass over a release that shares one, or has none.
	var before int64
	for _, first := range installFirst {
		assert.NotEmpty(t, first.name)
		assert.Greater(t, first.newestMigration, before, first.name)
		assert.LessOrEqual(t, first.newestMigration, previousRelease.newestMigration, first.name)
		before = first.newestMigration
	}
}

// The migrations are numbered from 1 with no gap. A fix released alone copies
// its migration from dev, and an unreleased one before it would leave a gap:
// the next release, which fills it, would not start on a server that took the
// fix, since Goose refuses a missing migration
// (https://pkg.go.dev/github.com/pressly/goose/v3#WithAllowOutofOrder).
func TestMigrationNumbers(t *testing.T) {
	// Given
	files, err := fs.ReadDir(migrations, "migrations")
	require.NoError(t, err)

	for i, file := range files {
		// When
		number, err := goose.NumericComponent(file.Name())

		// Then
		require.NoError(t, err)
		assert.Equal(t, int64(i+1), number, file.Name())
	}
}
