package search

import (
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"

	"amplop/internal/util/memberid"
)

// A rebuild covers every member and every owner the index keeps documents
// for, in order, each once.
func TestOwnersOf(t *testing.T) {
	ids := func(numbers ...int64) []memberid.ID {
		out := make([]memberid.ID, len(numbers))
		for n, number := range numbers {
			out[n] = memberid.From(number)
		}
		return out
	}

	for _, c := range []struct {
		name                   string
		members, indexed, want []memberid.ID
	}{
		{"no members and no index", nil, nil, nil},
		{"members alone are sorted", ids(3, 1, 2), nil, ids(1, 2, 3)},
		{"an owner in both is covered once", ids(2, 1), ids(9, 2), ids(1, 2, 9)},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When the two lists become one.
			got := ownersOf(c.members, c.indexed)

			// Then nobody is missing or covered twice.
			assert.Equal(t, c.want, got)
		})
	}
}

// What a rebuild still has to check is every document of a message it did
// not write.
func TestLeftovers(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()

	for _, row := range []struct {
		name                   string
		indexed, written, want []uuid.UUID
	}{
		{"none when each was written", []uuid.UUID{a, b}, []uuid.UUID{b, a, c}, nil},
		{"some, in the index's order", []uuid.UUID{c, a, b}, []uuid.UUID{a}, []uuid.UUID{c, b}},
		{"all when nothing was written", []uuid.UUID{a, b}, nil, []uuid.UUID{a, b}},
	} {
		t.Run(row.name, func(t *testing.T) {
			// When the documents are compared with the messages written.
			got := leftovers(row.indexed, row.written)

			// Then those of no message written are left.
			assert.Equal(t, row.want, got)
		})
	}
}
