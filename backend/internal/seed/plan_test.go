package seed

import (
	"crypto/sha256"
	"hash"
	"io"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ratio is how many of a count have what a row of [TestMix] names.
type ratio struct{ with, of int }

// add counts one more, and whether it has it.
func (r *ratio) add(has bool) {
	r.of++
	if has {
		r.with++
	}
}

// Over many messages each share of mix.go comes out as its constant says.
// The conversations' lengths and dates stay within their constants too.
func TestMix(t *testing.T) {
	t.Parallel()

	// Given the plan of a mailbox of the target size.
	const messages = 100_000
	box := &mailbox{plan: planMailbox(0, messages), texts: madeUp(100)}
	require.Len(t, box.plan, messages)

	// When its messages are made.
	type conversation struct {
		notice, startedByMember, spam, trash, received, labeled bool
		length                                                  int
	}
	conversations := map[int]*conversation{}
	var inbox, important, unread, starred, plain, attached, noticeAttached ratio
	kinds := make([]ratio, len(attachmentKinds))
	most := 0
	for n, p := range box.plan {
		m := box.message(n)
		in := func(mailbox string) bool { return slices.Contains(m.MailboxProviderIDs, mailbox) }
		c := conversations[p.conversation]
		if c == nil {
			c = &conversation{notice: p.notice, startedByMember: p.outgoing}
			conversations[p.conversation] = c
		} else {
			before := box.plan[p.answers]
			gap := p.at.Sub(before.at)
			assert.True(t, gap >= shortestGap && gap <= longestGap, "message %d came %s after the one it answers", n, gap)
			assert.NotEqual(t, before.outgoing, p.outgoing, "message %d answers its own writer", n)
		}
		c.length++
		c.spam, c.trash = c.spam || in("SPAM"), c.trash || in("TRASH")
		c.received = c.received || !p.outgoing
		c.labeled = c.labeled || slices.ContainsFunc(m.MailboxProviderIDs, func(id string) bool { return strings.HasPrefix(id, "Label_") })
		assert.False(t, p.at.Before(firstDay) || p.at.After(lastDay), "message %d is of %s", n, p.at)

		if place := in("SPAM") || in("TRASH"); !place && !p.outgoing {
			inbox.add(in("INBOX"))
		}
		if !p.outgoing {
			unread.add(!m.Seen)
		}
		starred.add(m.Flagged)
		if p.notice {
			noticeAttached.add(len(p.attachments) > 0)
			continue
		}
		if !in("SPAM") && !in("TRASH") {
			important.add(in("IMPORTANT"))
		}
		_, bodies := box.bodies(n)
		plain.add(len(bodies) == 1)
		attached.add(len(p.attachments) > 0)
		most = max(most, len(p.attachments))
		for _, a := range p.attachments {
			for kind := range kinds {
				kinds[kind].add(a.kind == kind)
			}
		}
	}
	var notice, answered, long, started, spam, trash, labeled ratio
	longest := 0
	for _, c := range conversations {
		notice.add(c.notice)
		if !c.notice {
			started.add(c.startedByMember)
			answered.add(c.length > 1)
			if c.length > 1 {
				long.add(c.length > mostShort)
			}
		}
		if c.received {
			spam.add(c.spam)
			trash.add(c.trash)
		}
		if !c.spam && !c.trash {
			labeled.add(c.labeled)
		}
		longest = max(longest, c.length)
	}

	// Then every share is its constant's, as near as chance leaves it.
	for name, row := range map[string]struct {
		got   ratio
		share int
	}{
		"notices, of conversations":                           {notice, noticeShare},
		"answered, of conversations between people":           {answered, answeredShare},
		"started by the member, of those":                     {started, startedShare},
		"spam, of conversations with a received message":      {spam, spamShare},
		"trash, of the same":                                  {trash, trashShare},
		"inbox, of other received messages":                   {inbox, inboxShare},
		"important, of messages between people":               {important, importantShare},
		"labeled, of conversations outside spam and trash":    {labeled, labeledShare},
		"unread, of received messages":                        {unread, unreadShare},
		"starred, of messages":                                {starred, starredShare},
		"plain text alone, of messages between people":        {plain, plainShare},
		"with an attachment, of messages between people":      {attached, attachedShare},
		"with an attachment, of notices":                      {noticeAttached, noticeAttachedShare},
		attachmentKinds[0].name + ", of people's attachments": {kinds[0], attachmentKinds[0].share},
		attachmentKinds[1].name + ", of people's attachments": {kinds[1], attachmentKinds[1].share},
		attachmentKinds[2].name + ", of people's attachments": {kinds[2], attachmentKinds[2].share},
		attachmentKinds[3].name + ", of people's attachments": {kinds[3], attachmentKinds[3].share},
		attachmentKinds[4].name + ", of people's attachments": {kinds[4], attachmentKinds[4].share},
	} {
		// The number of cases with a chance of p, of n, has the deviation
		// sqrt(n*p*(1-p)); one draw in a million lies past five of them.
		n, p := float64(row.got.of), float64(row.share)/100
		assert.InDelta(t, n*p, row.got.with, 5*math.Sqrt(n*p*(1-p)), "%s: %d of %d, not %d of 100", name, row.got.with, row.got.of, row.share)
	}
	assert.Equal(t, mostAttachments, most, "the most attachments of a message")
	// A long conversation can draw too few more messages to be told by its
	// length, so its share comes out a little lower.
	got := float64(long.with) / float64(long.of) * 100
	assert.True(t, got > 0.8*longShare && got < longShare, "%.1f of 100 answered conversations are long, not %d", got, longShare)
	assert.True(t, longest > longestExtra && longest <= mostShort+longestExtra, "the longest conversation has %d messages", longest)
}

// A mailbox smaller than one conversation still has the messages asked.
func TestPlanSmall(t *testing.T) {
	for messages := range 200 {
		assert.Len(t, planMailbox(0, messages), messages)
	}
}

// The numbers of a seeding and its changes are named beside a record's
// times, so the same ones must give the same mail on every machine and with
// every version of Go.
//
// A sum changes only when the mail does, or [madeUp]'s texts. A new one here
// means that every stack that holds the round's mail is refused, and that a
// record made of it before is of other mail: change it on purpose alone.
func TestSameMail(t *testing.T) {
	t.Parallel()
	seeder := &Seeder{settings: Settings{Progress: io.Discard}}
	boxes, facts, err := seeder.plan(Numbers{Members: 2, Messages: 500, Bytes: 40_000_000}, reading(madeUp(1_000)))
	require.NoError(t, err)
	assert.Equal(t, []string{"member1@amplop.example", "member2@amplop.example"}, facts.Addresses)

	for round, want := range []string{
		"621f71e19a414570da09b436818df61bc34fcb818d859f8e751538509ab37b71",
		"421c5689e6f216c3e7d6252c5514cee238fb36f673e617847f4fc33f481f5a54",
		"1f9d45b612b3874dc73e90240c7c0a30eb956e11b30ba8e326465b39669a49ec",
	} {
		sum, err := sumMail(t.Context(), boxes, round)

		require.NoError(t, err)
		assert.Equal(t, want, sum, "after %d changes", round)
	}
	assert.Zero(t, boxes[0].round, "a mailbox is left as it was")
}

// The sum holds every field that the tool fills of a mailbox, a message, and
// a part. A field amplop adds to one of them, and the tool then fills, turns
// this red until the sum holds it too. It empties a field, so it does not see
// one the sum rounds.
func TestSumHoldsFields(t *testing.T) {
	t.Parallel()
	boxes, _, err := (&Seeder{settings: Settings{Progress: io.Discard}}).plan(Numbers{Members: 1, Messages: 200, Bytes: 20_000_000}, reading(madeUp(500)))
	require.NoError(t, err)
	box, held := boxes[0], map[string]bool{}
	// check empties each filled field under v once, and expects another sum
	// of what add adds.
	check := func(v reflect.Value, add func(hash.Hash)) {
		sum := func() string {
			made := sha256.New()
			add(made)
			return string(made.Sum(nil))
		}
		eachField(v, v.Type().Name(), func(field reflect.Value, name string) {
			if field.IsZero() || held[name] {
				return
			}
			held[name] = true
			was, filled := sum(), reflect.ValueOf(field.Interface())
			field.SetZero()
			assert.NotEqual(t, was, sum(), "the sum leaves out %s", name)
			field.Set(filled)
		})
	}

	for _, m := range mailboxes() {
		check(reflect.ValueOf(&m).Elem(), func(sum hash.Hash) { addMailbox(sum, m) })
	}
	for n := range box.plan {
		m := box.message(n)
		check(reflect.ValueOf(&m).Elem(), func(sum hash.Hash) { addMessage(sum, m) })
		root, _, err := box.parts(n)
		require.NoError(t, err)
		check(reflect.ValueOf(&root).Elem(), func(sum hash.Hash) { addPart(sum, root, "") })
	}

	for _, name := range []string{"Mailbox.ProviderParentID", "Message.To.Address", "Message.References", "Part.Parts.Parts.BlobID"} {
		assert.True(t, held[name], "%s was never filled", name)
	}
}

// eachField calls visit with every field under v that is no struct or list
// of others, and its name, e.g. "Message.From.Name".
func eachField(v reflect.Value, name string, visit func(field reflect.Value, name string)) {
	_, isTime := v.Interface().(time.Time)
	switch {
	case v.Kind() == reflect.Struct && !isTime:
		for i := range v.NumField() {
			eachField(v.Field(i), name+"."+v.Type().Field(i).Name, visit)
		}
	case v.Kind() == reflect.Slice:
		for i := range v.Len() {
			eachField(v.Index(i), name, visit)
		}
	default:
		visit(v, name)
	}
}

func TestScale(t *testing.T) {
	t.Parallel()
	one := func(sizes ...int64) planned {
		var p planned
		for _, size := range sizes {
			p.attachments = append(p.attachments, attachment{size: size})
		}
		return p
	}
	for name, row := range map[string]struct {
		plan  []planned
		total int64
		want  []int64 // the attachments' sizes, in order
		err   error
	}{
		"weights take the bytes in proportion":              {[]planned{one(1, 2), one(), one(1)}, 400, []int64{100, 200, 100}, nil},
		"what rounding takes goes to a later one":           {[]planned{one(1), one(1), one(1)}, 100, []int64{33, 33, 34}, nil},
		"weights and bytes past 64 bits together lose none": {[]planned{one(math.MaxInt64 / 2), one(math.MaxInt64 / 2)}, 40_000_000, []int64{20_000_000, 20_000_000}, nil},
		"no attachment is fine with no bytes left":          {[]planned{one()}, 0, nil, nil},
		"text of more than the bytes is refused":            {[]planned{one(1)}, -1, nil, errTextAlone},
		"no attachment for the bytes left is refused":       {[]planned{one(), one()}, 1, nil, errNoFiles},
		"a message at Gmail's limit is taken":               {[]planned{one(1, 1)}, largestAttached, []int64{largestAttached / 2, largestAttached / 2}, nil},
		"a message over it, each file under it, is refused": {[]planned{one(1, 1)}, largestAttached + 2, nil, errLargestMail},
	} {
		t.Run(name, func(t *testing.T) {
			err := scale(row.plan, row.total)

			require.ErrorIs(t, err, row.err)
			if row.err != nil {
				return
			}
			var got []int64
			for _, p := range row.plan {
				for _, a := range p.attachments {
					got = append(got, a.size)
				}
			}
			assert.Equal(t, row.want, got)
		})
	}
}
