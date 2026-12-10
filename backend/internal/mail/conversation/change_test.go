package conversation

import (
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	inInbox   = Place{View: ViewInbox}
	inSpam    = Place{View: ViewSpam}
	inTrash   = Place{View: ViewTrash}
	labelWork = Place{Mailbox: uuid.MustParse("00000000-0000-4000-8000-0000000000f1")}
	idE       = uuid.MustParse("00000000-0000-4000-8000-00000000000e")
)

var (
	idA = uuid.MustParse("00000000-0000-4000-8000-00000000000a")
	idB = uuid.MustParse("00000000-0000-4000-8000-00000000000b")
	idC = uuid.MustParse("00000000-0000-4000-8000-00000000000c")
	idD = uuid.MustParse("00000000-0000-4000-8000-00000000000d")
)

// A change must change something, name each place once, and only places
// a change reaches.
func TestValidateChange(t *testing.T) {
	for _, c := range []struct {
		name   string
		change Change
		want   error
	}{
		{"a place", Change{Add: []Place{inInbox}}, nil},
		{"a mark", Change{Starred: MarkSet}, nil},
		{"a label out, Trash in", Change{Add: []Place{inTrash}, Remove: []Place{labelWork}}, nil},
		{"nothing", Change{}, ErrEmptyChange},
		{"added and removed", Change{Add: []Place{inInbox}, Remove: []Place{inInbox}}, ErrPlaceTwice},
		{"added twice", Change{Add: []Place{inSpam, inSpam}}, ErrPlaceTwice},
		{"Sent", Change{Add: []Place{{View: ViewSent}}}, ErrUnchangeablePlace},
		{"Starred", Change{Remove: []Place{{View: ViewStarred}}}, ErrUnchangeablePlace},
		{"All mail", Change{Add: []Place{{View: ViewAll}}}, ErrUnchangeablePlace},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.ErrorIs(t, ValidateChange(c.change), c.want)
		})
	}
}

// Every action reaches what it changes: a move its places, a mark that
// mark; a new action fails here until it says.
func TestActionReach(t *testing.T) {
	for _, action := range Actions {
		assert.NotZero(t, action.Reach(), string(action))
	}
	assert.Equal(t, ReachPlaces, ActionTrash.Reach())
	assert.Equal(t, ReachStar, ActionUnstar.Reach())
	assert.Equal(t, ReachUnread, ActionRead.Reach())
}

// A change reaches what it names.
func TestChangeReach(t *testing.T) {
	assert.Equal(t, ReachPlaces, Change{Remove: []Place{labelWork}}.reach())
	assert.Equal(t, ReachStar|ReachUnread, Change{Starred: MarkSet, Unread: MarkCleared}.reach())
	assert.Equal(t, ReachPlaces|ReachUnread, Change{Add: []Place{inInbox}, Unread: MarkSet}.reach())
}

// A change names its places by the provider IDs of the conversation's own
// account, and keeps its marks; a place that account lacks is a label not
// found.
func TestModificationOf(t *testing.T) {
	const account, other = int64(1), int64(2)
	labelHome := Place{Mailbox: uuid.MustParse("00000000-0000-4000-8000-0000000000f2")}
	mailboxes := []PlaceMailbox{
		{AccountID: account, Place: inInbox, ProviderID: "INBOX"},
		{AccountID: account, Place: labelWork, ProviderID: "Label_1"},
		{AccountID: other, Place: inInbox, ProviderID: "INBOX-2"},
		{AccountID: other, Place: labelHome, ProviderID: "Label_2"},
	}
	for name, c := range map[string]struct {
		change Change
		want   Modification
		err    error
	}{
		"places and marks": {
			Change{Add: []Place{labelWork}, Remove: []Place{inInbox}, Starred: MarkSet, Unread: MarkCleared},
			Modification{AddMailboxes: []string{"Label_1"}, RemoveMailboxes: []string{"INBOX"}, Starred: MarkSet, Unread: MarkCleared},
			nil,
		},
		"marks alone": {
			Change{Starred: MarkCleared},
			Modification{AddMailboxes: []string{}, RemoveMailboxes: []string{}, Starred: MarkCleared},
			nil,
		},
		"another account's label to add":    {Change{Add: []Place{labelHome}}, Modification{}, ErrLabelNotFound},
		"another account's label to remove": {Change{Remove: []Place{labelHome}}, Modification{}, ErrLabelNotFound},
		"a view the account lacks":          {Change{Add: []Place{inSpam}}, Modification{}, ErrLabelNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			modification, err := modificationOf(c.change, account, mailboxes)

			require.ErrorIs(t, err, c.err)
			assert.Equal(t, c.want, modification)
		})
	}
}
