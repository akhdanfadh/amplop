package mailsync

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// complete100 is a poll of a complete account at position 100.
var complete100 = PollFrom{Scope: PollComplete, Position: "100"}

var pollMailboxes = []Mailbox{
	{ProviderID: "INBOX", Name: "INBOX", Role: RoleInbox},
	{ProviderID: "Label_work", Name: "Work"},
}

// A poll polls once more only when the stored request time changed since
// the one it saw, whatever the clocks say.
func TestPollRequestedSince(t *testing.T) {
	seen := ruleNow.Add(-time.Minute)
	for name, tc := range map[string]struct {
		seen, stored *time.Time
		again        bool
	}{
		"never requested":          {},
		"no newer request":         {seen: &seen, stored: &seen},
		"the first request":        {stored: &seen, again: true},
		"a newer request":          {seen: &seen, stored: new(seen.Add(time.Second)), again: true},
		"a newer request, earlier": {seen: &seen, stored: new(seen.Add(-time.Hour)), again: true},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.again, requestedSince(tc.seen, tc.stored))
		})
	}
}

// A page is applied in parts of bounded size: its deletes and updates,
// then its fetches, and a page that changed nothing in one empty part.
func TestPollParts(t *testing.T) {
	ids := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s-%d", prefix, i)
		}
		return out
	}
	updates := make([]MessageUpdate, applyWrites)
	page := ChangePage{
		Deleted: ids("d", applyWrites+1),
		Update:  updates,
		Fetch:   ids("f", 2*applyFetches+1),
		Reread:  ids("r", 1),
	}

	parts := pageParts(page)

	var sizes []int
	for _, part := range parts {
		sizes = append(sizes, len(part.deleted)+len(part.updated)+len(part.fetch))
	}
	assert.Equal(t, []int{applyWrites, 1, applyWrites, applyFetches, applyFetches, 1, 1}, sizes)
	assert.Nil(t, parts[3].reread)
	assert.Equal(t, map[string]bool{"r-0": true}, parts[6].reread)
	assert.Len(t, pageParts(ChangePage{}), 1)
}

// A part out of range is refused before anything is read or written.
func TestPollPartRange(t *testing.T) {
	_, err := (&Service{}).ApplyChanges(t.Context(), 1, complete100, "", ChangePage{Position: "200"}, 1)

	require.Error(t, err)
}

// A part saves the messages added and applies the reread ones as updates,
// so a reread message the copy does not hold stays out.
func TestPollSplitFetched(t *testing.T) {
	added := Message{ProviderID: "added", MailboxProviderIDs: []string{"INBOX"}, Version: 7}
	reread := Message{ProviderID: "reread", MailboxProviderIDs: []string{}, Seen: true, Flagged: true, Version: 9}

	saved, updated := splitFetched([]Message{added, reread}, map[string]bool{"reread": true})

	assert.Equal(t, []Message{added}, saved)
	assert.Equal(t, []MessageUpdate{{ProviderID: "reread", MailboxProviderIDs: []string{}, Seen: true, Flagged: true, Version: 9}}, updated)
}

// A poll's state is the one it expects only at its position, and complete
// or, during a copy, running at the copy's generation.
func TestPollFromHolds(t *testing.T) {
	duringCopy := PollFrom{Scope: PollDuringCopy, Position: "100", Generation: 2}
	for name, tc := range map[string]struct {
		from  PollFrom
		state SyncState
		holds bool
	}{
		"complete":                      {from: complete100, state: SyncState{Status: StatusComplete, Generation: 2, Position: "100"}, holds: true},
		"complete, the position moved":  {from: complete100, state: SyncState{Status: StatusComplete, Generation: 2, Position: "150"}},
		"complete, running a copy":      {from: complete100, state: SyncState{Status: StatusRunning, Generation: 2, Position: "100"}},
		"during a copy":                 {from: duringCopy, state: SyncState{Status: StatusRunning, Generation: 2, Position: "100"}, holds: true},
		"during a copy, complete":       {from: duringCopy, state: SyncState{Status: StatusComplete, Generation: 2, Position: "100"}},
		"during a copy, a newer one":    {from: duringCopy, state: SyncState{Status: StatusRunning, Generation: 3, Position: "100"}},
		"during a copy, position moved": {from: duringCopy, state: SyncState{Status: StatusRunning, Generation: 2, Position: "150"}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.holds, tc.from.holds(tc.state))
		})
	}
}

// A message or update naming a mailbox the provider no longer lists keeps
// only the mailboxes it lists, and what it was given stays as it was.
func TestPollKnownMailboxes(t *testing.T) {
	saved := []Message{{ProviderID: "m1", MailboxProviderIDs: []string{"INBOX", "Label_gone"}}}
	updated := []MessageUpdate{{ProviderID: "m2", MailboxProviderIDs: []string{"Label_gone", "Label_work"}}}

	keptSaved, keptUpdated := withKnownMailboxes(pollMailboxes, saved, updated)
	noneSaved, noneUpdated := withKnownMailboxes([]Mailbox{}, saved, updated)

	assert.Equal(t, []string{"INBOX"}, keptSaved[0].MailboxProviderIDs)
	assert.Equal(t, []string{"Label_work"}, keptUpdated[0].MailboxProviderIDs)
	assert.Empty(t, noneSaved[0].MailboxProviderIDs)
	assert.Empty(t, noneUpdated[0].MailboxProviderIDs)
	assert.Equal(t, []string{"INBOX", "Label_gone"}, saved[0].MailboxProviderIDs)
	assert.Equal(t, []string{"Label_gone", "Label_work"}, updated[0].MailboxProviderIDs)
}

// A part of a poll writes only while the account is as the poll expects.
// Only the last part of the last page moves the position, so a poll
// stopped midway starts over from it; for a complete account it also
// records the sync and clears a failure, which during a copy the full
// sync's finish does. The last part may find its own position already
// written, as on a resumed run; an earlier part may not.
func TestPollChangesApplied(t *testing.T) {
	failedAt := ruleNow.Add(-time.Hour)
	duringCopy := PollFrom{Scope: PollDuringCopy, Position: "100", Generation: 2}
	complete := SyncState{Status: StatusComplete, Generation: 1, Position: "100", Failure: FailureProvider, FailedAt: &failedAt}
	running := SyncState{Status: StatusRunning, Generation: 2, Position: "100", Failure: FailureProvider, FailedAt: &failedAt}
	at := func(state SyncState, position string) SyncState {
		state.Position = position
		return state
	}
	synced := func(state SyncState, position string) SyncState {
		state.Position = position
		state.LastSyncedAt = &ruleNow
		state.Failure = ""
		state.FailedAt = nil
		return state
	}
	saved := []Message{{ProviderID: "arrived"}}
	for name, tc := range map[string]struct {
		from    PollFrom
		current SyncState
		after   *string
		want    SyncState
		err     error
	}{
		"an earlier part":                      {from: complete100, current: complete, want: complete},
		"the last part":                        {from: complete100, current: complete, after: new("200"), want: synced(complete, "200")},
		"the last part again":                  {from: complete100, current: at(complete, "200"), after: new("200"), want: synced(complete, "200")},
		"an earlier part, the position moved":  {from: complete100, current: at(complete, "200"), err: ErrSuperseded},
		"the last part, the position moved on": {from: complete100, current: at(complete, "300"), after: new("200"), err: ErrSuperseded},
		"a full sync started since":            {from: complete100, current: at(running, "100"), after: new("200"), err: ErrSuperseded},
		"during a copy, an earlier part":       {from: duringCopy, current: running, want: running},
		"during a copy, the last part":         {from: duringCopy, current: running, after: new("150"), want: at(running, "150")},
		"during a copy, the last part again":   {from: duringCopy, current: at(running, "150"), after: new("150"), want: at(running, "150")},
		"during a copy, a newer one runs":      {from: duringCopy, current: SyncState{Status: StatusRunning, Generation: 3, Position: "100"}, err: ErrSuperseded},
		"during a copy, the account complete":  {from: duringCopy, current: at(complete, "100"), after: new("150"), err: ErrSuperseded},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := changesApplied(tc.current, tc.from, tc.after, Change{Saved: saved}, ruleNow)

			require.ErrorIs(t, err, tc.err)
			if tc.err != nil {
				return
			}
			assert.Equal(t, Change{State: tc.want, Saved: saved}, got)
		})
	}
}

// A failed poll records its failure now and keeps the account complete,
// while the account is still complete at the poll's position.
func TestPollFailed(t *testing.T) {
	for name, tc := range map[string]struct {
		current SyncState
		want    SyncState
		err     error
	}{
		"complete":           {current: SyncState{Status: StatusComplete, Generation: 1, Position: "100"}, want: SyncState{Status: StatusComplete, Generation: 1, Position: "100", Failure: FailureProvider, FailedAt: &ruleNow}},
		"the position moved": {current: SyncState{Status: StatusComplete, Generation: 1, Position: "150"}, err: ErrSuperseded},
		"a full sync runs":   {current: SyncState{Status: StatusRunning, Generation: 2, Position: "100"}, err: ErrSuperseded},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := pollFailed(tc.current, "100", FailureProvider, ruleNow)

			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, got)
		})
	}
}
