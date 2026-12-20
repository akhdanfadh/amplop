package messagecontent

import (
	"errors"
	"iter"
	"slices"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sweep goes on past a batch with nothing to delete, and ends at the
// first it deletes from, saying more may remain, or at the listing's end.
func TestSweep(t *testing.T) {
	const size = 2
	refs := make([]Ref, 5)
	for i := range refs {
		refs[i] = Ref{Account: 1, ID: uuid.New()}
	}
	errList, errDelete := errors.New("listing failed"), errors.New("delete failed")
	for name, c := range map[string]struct {
		listing   iter.Seq2[Ref, error]
		unused    []Ref
		deleteErr error

		batches [][]Ref // those asked about, in order
		deleted int
		more    bool
		err     error
	}{
		"nothing stored":         {listing: listed(nil, nil)},
		"nothing unused":         {listing: listed(refs, nil), batches: [][]Ref{refs[0:2], refs[2:4], refs[4:]}},
		"past a clean batch":     {listing: listed(refs, nil), unused: refs[2:4], batches: [][]Ref{refs[0:2], refs[2:4]}, deleted: 2, more: true},
		"one of the first batch": {listing: listed(refs, nil), unused: refs[1:2], batches: [][]Ref{refs[0:2]}, deleted: 1, more: true},
		"the short last batch":   {listing: listed(refs, nil), unused: refs[4:], batches: [][]Ref{refs[0:2], refs[2:4], refs[4:]}, deleted: 1},
		"the listing fails":      {listing: listed(refs[:3], errList), batches: [][]Ref{refs[0:2]}, err: errList},
		"a batch's delete fails": {listing: listed(refs, nil), unused: refs, deleteErr: errDelete, batches: [][]Ref{refs[0:2]}, err: errDelete},
		"the last delete fails":  {listing: listed(refs[:1], nil), unused: refs, deleteErr: errDelete, batches: [][]Ref{refs[0:1]}, err: errDelete},
	} {
		t.Run(name, func(t *testing.T) {
			var batches [][]Ref

			deleted, more, err := sweep(c.listing, size, func(batch []Ref) (int, error) {
				// A copy: the sweep fills the same batch again.
				batches = append(batches, slices.Clone(batch))
				if c.deleteErr != nil {
					return 0, c.deleteErr
				}
				count := 0
				for _, ref := range batch {
					if slices.Contains(c.unused, ref) {
						count++
					}
				}
				return count, nil
			})

			require.ErrorIs(t, err, c.err)
			assert.Equal(t, c.batches, batches)
			assert.Equal(t, c.deleted, deleted)
			assert.Equal(t, c.more, more)
		})
	}
}

// listed yields refs, then err unless it is nil, as [Store.ListOlder] does.
func listed(refs []Ref, err error) iter.Seq2[Ref, error] {
	return func(yield func(Ref, error) bool) {
		for _, ref := range refs {
			if !yield(ref, nil) {
				return
			}
		}
		if err != nil {
			yield(Ref{}, err)
		}
	}
}

// Only content storage says no part names is deleted, each under its own
// account.
func TestRefsWith(t *testing.T) {
	named, unused, other := Ref{Account: 1, ID: uuid.New()}, Ref{Account: 1, ID: uuid.New()}, Ref{Account: 2, ID: uuid.New()}

	assert.Equal(t, []Ref{unused, other}, refsWith([]Ref{named, unused, other}, []uuid.UUID{other.ID, unused.ID}))
	assert.Empty(t, refsWith([]Ref{named}, nil))
}
