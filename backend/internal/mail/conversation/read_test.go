package conversation

import (
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
)

// A message answers the one whose Message-ID is the last of its
// In-Reply-To; of two copies of one Message-ID, the first; none for a
// parent amplop lacks, or for itself.
func TestLinkAnswers(t *testing.T) {
	ids := make([]uuid.UUID, 7)
	for i := range ids {
		ids[i] = uuid.New()
	}
	none := uuid.Nil()
	for name, c := range map[string]struct {
		messages []Message
		want     []uuid.UUID
	}{
		"a reply": {
			[]Message{{ID: ids[0], MessageID: "<a@x>"}, {ID: ids[1], InReplyTo: []string{"<a@x>"}}},
			[]uuid.UUID{none, ids[0]},
		},
		"a parent amplop lacks": {
			[]Message{{ID: ids[0], MessageID: "<a@x>"}, {ID: ids[1], InReplyTo: []string{"<gone@x>"}}},
			[]uuid.UUID{none, none},
		},
		"the last parent named": {
			[]Message{{ID: ids[0], MessageID: "<a@x>"}, {ID: ids[1], MessageID: "<b@x>"}, {ID: ids[2], InReplyTo: []string{"<a@x>", "<b@x>"}}},
			[]uuid.UUID{none, none, ids[1]},
		},
		"the first of two copies": {
			[]Message{{ID: ids[0], MessageID: "<a@x>"}, {ID: ids[1], MessageID: "<a@x>"}, {ID: ids[2], InReplyTo: []string{"<a@x>"}}},
			[]uuid.UUID{none, none, ids[0]},
		},
		"itself": {
			[]Message{{ID: ids[0], MessageID: "<a@x>", InReplyTo: []string{"<a@x>"}}},
			[]uuid.UUID{none},
		},
		"no Message-ID matches no parent": {
			[]Message{{ID: ids[0]}, {ID: ids[1], InReplyTo: []string{""}}},
			[]uuid.UUID{none, none},
		},
	} {
		t.Run(name, func(t *testing.T) {
			linkAnswers(c.messages)

			answers := make([]uuid.UUID, len(c.messages))
			for i, m := range c.messages {
				answers[i] = m.Answers
			}
			assert.Equal(t, c.want, answers)
		})
	}
}
