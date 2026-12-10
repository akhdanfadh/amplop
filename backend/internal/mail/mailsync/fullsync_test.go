package mailsync

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A full sync's window starts Window before now, or reaches back to just
// before the oldest message the copy holds when that is older, so a full
// sync run again brings every stored message current.
func TestFullSyncWindowStart(t *testing.T) {
	recent := ruleNow.Add(-time.Hour)
	edge := ruleNow.Add(-Window)
	older := ruleNow.Add(-Window - 30*24*time.Hour)
	for name, tc := range map[string]struct {
		oldest *time.Time
		since  time.Time
	}{
		"none held":             {since: ruleNow.Add(-Window)},
		"held inside":           {oldest: &recent, since: ruleNow.Add(-Window)},
		"held at the window":    {oldest: &edge, since: edge.Add(-time.Second)},
		"held before the start": {oldest: &older, since: older.Add(-time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.since, windowStart(ruleNow, tc.oldest))
		})
	}
}

// A page keeps only the messages received after the window's start: the
// provider may list a message up to a second before it.
func TestFullSyncInWindow(t *testing.T) {
	since := ruleNow.Add(-Window)
	message := func(id string, at time.Time) Message { return Message{ProviderID: id, InternalDate: at} }
	listed := []Message{
		message("after", since.Add(time.Millisecond)),
		message("at", since),
		message("just before", since.Add(-500*time.Millisecond)),
		message("a second before", since.Add(-time.Second)),
		message("recent", ruleNow),
	}

	kept := inWindow(listed, since)

	assert.Equal(t, []Message{listed[0], listed[4]}, kept)
}

// The sweep goes on while a batch is full, and stops after a short one.
func TestFullSyncMoreEarlier(t *testing.T) {
	for name, tc := range map[string]struct {
		deleted int
		more    bool
	}{
		"a full batch":  {deleted: deleteBatch, more: true},
		"a short batch": {deleted: deleteBatch - 1},
		"none":          {deleted: 0},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.more, moreEarlier(tc.deleted))
		})
	}
}

// A full sync starts a new generation, running, at the position read,
// keeping what else the account's state holds.
func TestFullSyncStarted(t *testing.T) {
	failedAt := ruleNow.Add(-time.Hour)
	current := SyncState{Status: StatusComplete, Generation: 1, Position: "100", Failure: FailureProvider, FailedAt: &failedAt, LastSyncedAt: &failedAt}

	started := fullSyncStarted(current, "4096")

	assert.Equal(t, SyncState{Status: StatusRunning, Generation: 2, Position: "4096", Failure: FailureProvider, FailedAt: &failedAt, LastSyncedAt: &failedAt}, started)
}

// A full sync step writes only while the account runs at the step's
// generation.
func TestFullSyncIsRunning(t *testing.T) {
	run := Run{Generation: 2}
	for name, tc := range map[string]struct {
		state   SyncState
		running bool
	}{
		"running":        {state: SyncState{Status: StatusRunning, Generation: 2}, running: true},
		"a newer one":    {state: SyncState{Status: StatusRunning, Generation: 3}},
		"ended waiting":  {state: SyncState{Status: StatusWaiting, Generation: 2}},
		"ended complete": {state: SyncState{Status: StatusComplete, Generation: 2}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.running, isRunning(tc.state, run))
		})
	}
}

// A full sync's finish records it complete and synced now, clearing a
// failure, only while it is still the account's running one.
func TestFullSyncFinished(t *testing.T) {
	run := Run{Generation: 2}
	failedAt := ruleNow.Add(-time.Hour)
	for name, tc := range map[string]struct {
		current SyncState
		want    SyncState
		err     error
	}{
		"running": {
			current: SyncState{Status: StatusRunning, Generation: 2, Position: "100", Failure: FailureProvider, FailedAt: &failedAt},
			want:    SyncState{Status: StatusComplete, Generation: 2, Position: "100", LastSyncedAt: &ruleNow},
		},
		"a newer one runs": {current: SyncState{Status: StatusRunning, Generation: 3}, err: ErrSuperseded},
		"ended waiting":    {current: SyncState{Status: StatusWaiting, Generation: 2}, err: ErrSuperseded},
		"already complete": {current: SyncState{Status: StatusComplete, Generation: 2}, err: ErrSuperseded},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := fullSyncFinished(tc.current, run, ruleNow)

			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// A full sync that waits for its member goes back to waiting, and one that
// fails records its failure now, while it is still the account's; one that
// ended before its start gave it a generation ends the account's state as
// it is.
func TestFullSyncEnds(t *testing.T) {
	running := SyncState{Status: StatusRunning, Generation: 2, Position: "100"}
	complete := SyncState{Status: StatusComplete, Generation: 1, Position: "4096"}
	wait := func(run Run) func(SyncState) (SyncState, error) {
		return func(current SyncState) (SyncState, error) { return fullSyncWaiting(current, run) }
	}
	fail := func(run Run) func(SyncState) (SyncState, error) {
		return func(current SyncState) (SyncState, error) {
			return fullSyncFailed(current, run, FailureProvider, ruleNow)
		}
	}
	for name, tc := range map[string]struct {
		end     func(SyncState) (SyncState, error)
		current SyncState
		want    SyncState
		err     error
	}{
		"waits":                  {end: wait(Run{Generation: 2}), current: running, want: SyncState{Status: StatusWaiting, Generation: 2, Position: "100"}},
		"fails":                  {end: fail(Run{Generation: 2}), current: running, want: SyncState{Status: StatusFailed, Generation: 2, Position: "100", Failure: FailureProvider, FailedAt: &ruleNow}},
		"waits before its start": {end: wait(Run{}), current: complete, want: SyncState{Status: StatusWaiting, Generation: 1, Position: "4096"}},
		"fails before its start": {end: fail(Run{}), current: complete, want: SyncState{Status: StatusFailed, Generation: 1, Position: "4096", Failure: FailureProvider, FailedAt: &ruleNow}},
		"waits, superseded":      {end: wait(Run{Generation: 1}), current: running, err: ErrSuperseded},
		"fails, superseded":      {end: fail(Run{Generation: 1}), current: running, err: ErrSuperseded},
		"fails, already ended":   {end: fail(Run{Generation: 2}), current: SyncState{Status: StatusWaiting, Generation: 2}, err: ErrSuperseded},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.end(tc.current)

			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, got)
		})
	}
}
