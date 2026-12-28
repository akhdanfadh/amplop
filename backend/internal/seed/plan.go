package seed

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"slices"
	"time"
)

// planned is one message as the plan has it: all that decides its content
// but the words.
type planned struct {
	conversation int // the number of its conversation
	answers      int // the number of the message it answers; -1 for none
	at           time.Time
	notice       bool // from a service, not a person
	outgoing     bool // the member wrote it
	text, texts  int  // its first text of the mailbox's, and how many
	attachments  []attachment
}

type attachment struct {
	kind int // in attachmentKinds
	size int64
}

// random returns the generator of one thing of member's mailbox, e.g. of
// message 12: the same on every run and machine, whatever was drawn before.
//
// DESIGN: Everything drawn is a whole number: a floating-point one can
// differ in its last digit between processors.
func random(member int, thing string, n int) *rand.ChaCha8 {
	return rand.NewChaCha8(sha256.Sum256(fmt.Appendf(nil, "amplop-seed %d %s %d", member, thing, n)))
}

// share reports true in p of 100 cases.
func share(r *rand.Rand, p int) bool { return r.IntN(100) < p }

// planMailbox returns the messages of member's mailbox, oldest first. Their
// attachments' sizes are only weights, until [scale].
func planMailbox(member, messages int) []planned {
	r := rand.New(random(member, "plan", 0))
	type draft struct {
		planned
		order, previous int
	}
	drafts := make([]draft, 0, messages)
	for conversation := 0; len(drafts) < messages; conversation++ {
		notice, length := share(r, noticeShare), 1
		if !notice && share(r, answeredShare) {
			length = 2 + min(r.IntN(mostShort-1), r.IntN(mostShort-1))
			if share(r, longShare) {
				length += r.IntN(longestExtra + 1)
			}
		}
		length = min(length, messages-len(drafts))

		// How long after the first each message came, so that the
		// conversation starts early enough to end by the last day.
		after := make([]time.Duration, length)
		for i := 1; i < length; i++ {
			after[i] = after[i-1] + shortestGap + time.Duration(r.Int64N(int64(longestGap-shortestGap)))
		}
		start := firstDay.Add(time.Duration(r.Int64N(int64(lastDay.Sub(firstDay) - after[length-1]))))

		outgoing, previous := !notice && share(r, startedShare), -1
		for i := range length {
			d := draft{order: len(drafts), previous: previous}
			d.conversation, d.at, d.notice, d.outgoing = conversation, start.Add(after[i]).Truncate(time.Second), notice, outgoing
			d.texts = 1
			if notice {
				d.texts += r.IntN(mostTexts)
			}
			if notice && share(r, noticeAttachedShare) {
				d.attachments = []attachment{drawSize(r, pdf)}
			}
			if !notice && share(r, attachedShare) {
				for range 1 + min(r.IntN(mostAttachments), r.IntN(mostAttachments)) {
					d.attachments = append(d.attachments, drawAttachment(r))
				}
			}
			previous, outgoing = d.order, !outgoing
			drafts = append(drafts, d)
		}
	}

	slices.SortFunc(drafts, func(a, b draft) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.order, b.order)) })
	numbers := make([]int, len(drafts))
	for n, d := range drafts {
		numbers[d.order] = n
	}
	plan := make([]planned, len(drafts))
	text := 0
	for n, d := range drafts {
		plan[n] = d.planned
		plan[n].answers = -1
		if d.previous >= 0 {
			plan[n].answers = numbers[d.previous]
		}
		plan[n].text = text
		text += d.texts
	}
	return plan
}

// drawAttachment draws an attachment of any kind.
func drawAttachment(r *rand.Rand) attachment {
	draw, kind := r.IntN(100), 0
	for draw >= attachmentKinds[kind].share {
		draw -= attachmentKinds[kind].share
		kind++
	}
	return drawSize(r, kind)
}

// drawSize draws an attachment of kind, its size only a weight until
// [scale].
func drawSize(r *rand.Rand, kind int) attachment {
	k := attachmentKinds[kind]
	low := k.smallest << r.IntN(k.doublings)
	return attachment{kind: kind, size: low + r.Int64N(low)}
}

// Errors for numbers no mailbox of this mix can have.
var (
	errTextAlone   = errors.New("the messages' text alone holds more than the gigabytes asked: ask for more gigabytes or fewer messages")
	errNoFiles     = errors.New("too few messages: none has an attachment that could hold the gigabytes asked")
	errLargestMail = fmt.Errorf("the gigabytes asked would need a message with over %d MB of attachments, more than Gmail takes: ask for fewer gigabytes or more messages", largestAttached/1_000_000)
)

// scale turns the attachments' weights in plan into sizes that make
// exactly total bytes.
func scale(plan []planned, total int64) error {
	if total < 0 {
		return errTextAlone
	}
	var weights uint64
	for _, m := range plan {
		for _, a := range m.attachments {
			weights += uint64(a.size)
		}
	}
	if weights == 0 {
		if total == 0 {
			return nil
		}
		return errNoFiles
	}
	var before, given uint64
	for _, m := range plan {
		var attached int64
		for i := range m.attachments {
			before += uint64(m.attachments[i].size)
			// The sum up to here, scaled, so what rounding takes from one
			// file goes to a later one.
			high, low := bits.Mul64(before, uint64(total))
			upTo, _ := bits.Div64(high, low, weights)
			m.attachments[i].size = int64(upTo - given)
			attached += m.attachments[i].size
			given = upTo
		}
		if attached > largestAttached {
			return errLargestMail
		}
	}
	return nil
}
