package seed

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/messagecontent"
)

// Each part's row says the size of what is stored for it, under an ID of
// its own, and a notice's HTML has the bytes mix.go names. The size on the
// disk that a record gives rests on which files amplop's packing makes
// smaller ([attachmentKinds]).
func TestParts(t *testing.T) {
	t.Parallel()

	// Given a mailbox, with sizes for its attachments.
	box, err := newMailbox(0, Numbers{Members: 1, Messages: 300, Bytes: 30_000_000}, madeUp(1_000))
	require.NoError(t, err)

	files, total := 0, int64(0)
	packed := map[bool]int{} // the attachments, by whether their kind is packed
	stored := map[string]bool{}
	for n := range box.plan {
		// When a message's parts are made.
		root, contents, err := box.parts(n)
		require.NoError(t, err)

		// Then every part that is no multipart has its content.
		var leaves []messagecontent.Part
		var walk func(messagecontent.Part)
		walk = func(part messagecontent.Part) {
			if part.Kind != messagecontent.KindMultipart {
				leaves = append(leaves, part)
			}
			for _, under := range part.Parts {
				walk(under)
			}
		}
		walk(root)
		require.Len(t, contents, len(leaves), "message %d", n)
		attached := box.plan[n].attachments
		body := len(leaves) - len(attached) // the parts of its text
		for i, leaf := range leaves {
			raw, err := io.ReadAll(contents[i].bytes)
			require.NoError(t, err)
			assert.Equal(t, contents[i].id, leaf.BlobID, "message %d, part %s", n, leaf.ID)
			assert.Len(t, raw, int(leaf.Size), "message %d, part %s", n, leaf.ID)
			assert.Equal(t, leaf.Size, contents[i].size)
			assert.False(t, stored[leaf.BlobID.String()], "message %d, part %s: its ID is another's", n, leaf.ID)
			stored[leaf.BlobID.String()] = true
			files, total = files+1, total+leaf.Size
			if i < body {
				continue
			}
			kind := attachmentKinds[attached[i-body].kind]
			packed[kind.packed]++
			if kind.packed {
				assert.GreaterOrEqual(t, gzipSize(t, raw), len(raw), "%s of message %d packs", leaf.Filename, n)
			} else {
				assert.Less(t, gzipSize(t, raw), len(raw), "%s of message %d does not pack", leaf.Filename, n)
			}
		}
		if box.plan[n].notice {
			// One row more than drawn at the most, whose text is the archive's.
			assert.GreaterOrEqual(t, leaves[0].Size, int64(smallestNotice))
			assert.Less(t, leaves[0].Size, int64(largestNotice+1_000))
		}
	}
	assert.Positive(t, packed[true])
	assert.Positive(t, packed[false])
	assert.Equal(t, box.files, files)
	assert.Equal(t, int64(30_000_000), total)
}

// A plan with a message amplop would refuse has no sum, so nothing of it is
// saved.
func TestSumRefusedMessage(t *testing.T) {
	box := &mailbox{plan: []planned{{answers: -1, attachments: make([]attachment, messagecontent.MaxParts)}}, texts: madeUp(1)}

	_, err := sumMail(t.Context(), []*mailbox{box}, 0)

	require.ErrorIs(t, err, messagecontent.ErrTooManyParts)
}

// gzipSize returns the bytes raw takes as amplop stores it, in gzip's
// default packing (mail/messagecontent/folder).
func gzipSize(t *testing.T, raw []byte) int {
	t.Helper()
	var packed bytes.Buffer
	zipped := gzip.NewWriter(&packed)
	_, err := zipped.Write(raw)
	require.NoError(t, err)
	require.NoError(t, zipped.Close())
	return packed.Len()
}

// A table holds the words of the mailbox's own texts, so it packs as words
// do: eight to a line, each line under its text's number in the table.
func TestTable(t *testing.T) {
	box := &mailbox{offset: 1, texts: []Text{{Body: "of another mailbox"}, {Body: "not asked"}, {Body: "one two\n\nthree"}, {Body: "a b c d e f g h i"}}}
	want := "0,one,two,three\n1,a,b,c,d,e,f,g,h\n1,i\n2,of,another,mailbox\n3,not,asked\n"

	assert.Equal(t, want, string(box.table(1, int64(len(want)))))
	assert.Equal(t, want[:20], string(box.table(1, 20)), "cut to its size")
}

func TestTurnAround(t *testing.T) {
	for line, want := range map[string]string{
		"a\tbc  d": "d  bc\ta",
		"  é b ":   " b é  ",
		"alone":    "alone",
		"":         "",
	} {
		assert.Equal(t, want, turnAround(line))
		assert.Equal(t, line, turnAround(want), "turned back")
	}
}

// Every other change turns a text's words back.
func TestText(t *testing.T) {
	const made, turned = "one two\n\nthree  four", "two one\n\nfour  three"
	box := &mailbox{texts: []Text{{Subject: "Lunch", Body: made}}}
	for round, want := range []string{made, turned, made, turned} {
		box.round = round

		assert.Equal(t, Text{Subject: "Lunch", Body: want}, box.text(0), "round %d", round)
	}
}

// A preview is cut between two letters: PostgreSQL stores no half of one.
func TestPreviewWhole(t *testing.T) {
	// Wherever the cut falls: the second letter, of two bytes, comes ever
	// later behind the spaces.
	for spaces := range 3_000 {
		got := preview("a" + strings.Repeat(" ", spaces) + "ö")

		require.Contains(t, []string{"a", "a ö", "aö"}, got, "%d spaces", spaces)
	}
}

func TestSubject(t *testing.T) {
	box := &mailbox{
		texts: []Text{{Subject: "Lunch"}, {Subject: "Of the answer"}, {Subject: "RE: Lunch"}, {Subject: "Unused"}, {}},
		plan:  []planned{{answers: -1}, {answers: 0, text: 1}, {answers: 1, text: 3}, {answers: -1, text: 2}, {answers: 3}, {answers: -1, text: 4}},
	}
	want := []string{"Lunch", "Re: Lunch", "Re: Lunch", "RE: Lunch", "RE: Lunch", ""}
	for n := range want {
		assert.Equal(t, want[n], box.subject(n))
	}

	box.round = 2

	for n := range want[:5] {
		assert.Equal(t, want[n]+" changed2", box.subject(n))
	}
	assert.Equal(t, "changed2", box.subject(5))
}
