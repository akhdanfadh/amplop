package messagecontent

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every text part is read once, as shown or as hidden, and a forwarded
// message's text as neither.
func TestHiddenTexts(t *testing.T) {
	// Each with its own blob, as a saved part has, which tells them apart.
	stored := func(part Part) Part {
		part.BlobID = uuid.New()
		return part
	}
	for name, c := range map[string]struct {
		root   Part
		shown  []string
		hidden []string
	}{
		"one text": {
			stored(plainPart("")),
			[]string{""}, nil,
		},
		"the plain alternative": {
			multipart(mediaAlternative, "", stored(plainPart("0")), stored(htmlPart("1"))),
			[]string{"1"}, []string{"0"},
		},
		"a footer beside the alternatives": {
			multipart("multipart/mixed", "",
				multipart(mediaAlternative, "0", stored(plainPart("0.0")), stored(htmlPart("0.1"))), stored(plainPart("1"))),
			[]string{"0.1", "1"}, []string{"0.0"},
		},
		"a text beside related HTML": {
			multipart(mediaRelated, "", stored(htmlPart("0")), stored(plainPart("1"))),
			[]string{"0"}, []string{"1"},
		},
		"a forwarded message": {
			multipart("multipart/mixed", "", stored(plainPart("0")),
				Part{ID: "1", MediaType: "message/rfc822", Kind: KindAttachment, Parts: []Part{stored(plainPart("1.0"))}}),
			[]string{"0"}, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			shown := Choose(c.root).Bodies

			assert.Equal(t, c.shown, ids(shown))
			assert.Equal(t, c.hidden, ids(hiddenTexts(c.root, shown)))
		})
	}
}

// The parts share both limits: each gets the bytes those before it left,
// and one past either limit gets none.
func TestTextLimitsNext(t *testing.T) {
	limits := TextLimits{Parts: 3, Bytes: 10}
	for name, c := range map[string]struct {
		limits TextLimits
		read   []int
		want   int
	}{
		"the first part":              {limits, nil, 10},
		"after one part":              {limits, []int{4}, 6},
		"after one it could not read": {limits, []int{0}, 10},
		"bytes spent":                 {limits, []int{4, 6}, 0},
		"parts spent, all empty":      {limits, []int{0, 0, 0}, 0},
		"no limits given":             {TextLimits{}, nil, 0},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, c.want, c.limits.next(c.read)) })
	}
}

// treeStorage gives root as the part tree of any message.
type treeStorage struct {
	Storage
	root Part
}

func (s treeStorage) MessageParts(context.Context, int64, uuid.UUID) (Part, bool, error) {
	return s.root, true, nil
}

// failingStore stands for a disk that fails every read, and counts them.
type failingStore struct {
	Store
	asked int
}

func (s *failingStore) Get(context.Context, Ref) (io.ReadCloser, error) {
	s.asked++
	return nil, io.ErrUnexpectedEOF
}

// A part that can't be read counts toward the limit of parts, so a message
// with hundreds of them asks the store, and logs, no more often than one
// that can be read.
func TestTextsCountsUnreadable(t *testing.T) {
	// Given a message with more text parts than the limit, on a disk that
	// fails.
	limits := TextLimits{Parts: 2, Bytes: 10}
	texts := make([]Part, limits.Parts+1)
	for i := range texts {
		texts[i] = plainPart(string(rune('0' + i)))
		texts[i].BlobID = uuid.New()
	}
	store := &failingStore{}
	s := &Service{storage: treeStorage{root: multipart("multipart/mixed", "", texts...)}, store: store, logger: slog.New(slog.DiscardHandler)}

	// When its text is read for search.
	got, err := s.Texts(t.Context(), 42, uuid.New(), limits)

	// Then only as many parts as the limit are tried, and none is given.
	require.NoError(t, err)
	assert.Empty(t, got.Shown)
	assert.Equal(t, limits.Parts, store.asked)
}
