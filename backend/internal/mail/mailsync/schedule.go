package mailsync

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	// FailedRetryAfter is how long after a failed full sync the schedule
	// starts another.
	FailedRetryAfter = time.Hour
	// probeConcurrency bounds the position probes in flight at once in a
	// worker, amplop's choice: enough to probe an installation's accounts in
	// seconds, few enough to stay a small share of the provider's requests.
	probeConcurrency = 10
	// probeTimeout bounds one account's read of its position, amplop's
	// choice, so one slow account cannot hold the schedule; a probe that
	// times out starts a sync, whose own retries take over.
	probeTimeout = 20 * time.Second
	// probeBudget bounds one pass of [Service.Due], its read of the due
	// accounts included, amplop's choice: under the minute between runs, so
	// a pass started on time ends before the next minute's run. Accounts not
	// probed in time wait for a later run, and each minute's passes start at
	// another account (rotated).
	probeBudget = 40 * time.Second
)

// errStopped means an account's provider work stopped while it was
// probed.
var errStopped = errors.New("account's provider work stopped")

// DueSync is an account whose synchronization the schedule may start,
// with where its sync state stands.
type DueSync struct {
	AccountID int64
	Status    Status
	// Position is [SyncState.Position].
	Position string
	// Failure is [SyncState.Failure].
	Failure Failure
}

// Confirmed is a complete account whose position at the provider was found
// unchanged, so its copy matched the provider at a time.
type Confirmed struct {
	AccountID int64
	// Position is the stored [SyncState.Position] the provider's matched.
	Position string
	// At is when the provider answered.
	At time.Time
}

// Due returns, in ID order, the accounts whose provider work may run and
// whose sync run should start: those waiting for a full sync, those running
// one, those whose full sync failed [FailedRetryAfter] ago or longer, and
// those complete whose position at the provider moved, or that have a
// failure recorded, which a poll clears. A complete account whose position
// could not be read starts one too, unless a failure is already recorded
// for it. A complete account with no failure whose position did not move
// is confirmed as synced when the provider answered instead. Complete
// accounts not probed within probeBudget wait for a later run. A read of
// the due accounts that outlasts it is an error. Calls that overlap share
// one pass, run under the first one's ctx, and its answer or error; no
// caller may change the answer.
func (s *Service) Due(ctx context.Context) ([]int64, error) {
	// Several minutes' runs can start at once (dbosutil.Worker.AddSchedule
	// says when). One pass serves them all, so they share it, and
	// probeConcurrency holds.
	due, err, _ := s.passes.Do("", func() (any, error) { return s.pickDue(ctx) })
	if err != nil {
		return nil, err
	}
	return due.([]int64), nil
}

// pickDue is one pass of [Service.Due].
func (s *Service) pickDue(ctx context.Context) ([]int64, error) {
	// The budget covers the read too: calls that come later wait for this
	// pass, so a read that hangs would hold them all.
	budget, cancel := context.WithTimeout(ctx, probeBudget)
	defer cancel()
	now := s.now()
	due, err := s.storage.DueSyncs(budget, now.Add(-FailedRetryAfter))
	if err != nil {
		return nil, err
	}

	started, complete := splitDue(due)
	started = append(started, probeAll(budget, rotated(complete, now), probeConcurrency, s.probeAccount)...)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.Sort(started)
	return started, nil
}

// splitDue returns the IDs of those of due that start a sync now, and the
// complete ones, whose position is probed first.
func splitDue(due []DueSync) ([]int64, []DueSync) {
	var started []int64
	var complete []DueSync
	for _, account := range due {
		if account.Status == StatusComplete {
			complete = append(complete, account)
			continue
		}
		// A running account starts one too: a run can end without recording
		// how, e.g. when storage stayed down past the last step's retries,
		// which would leave it running with no run, and starting one whose
		// run still lives gives that run back (one sync per account).
		started = append(started, account.AccountID)
	}
	return started, complete
}

// probeAll calls probe for each of accounts, at most concurrency at once,
// until ctx ends, and returns the IDs of the accounts whose probe reported
// true. An account whose probe has not begun when ctx ends is not probed.
func probeAll(ctx context.Context, accounts []DueSync, concurrency int, probe func(context.Context, DueSync) bool) []int64 {
	var (
		mu      sync.Mutex
		started []int64
		wg      sync.WaitGroup
	)
	slots := make(chan struct{}, concurrency)
	for _, account := range accounts {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if !probe(ctx, account) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			started = append(started, account.AccountID)
		})
	}
	wg.Wait()
	return started
}

// probeAccount reads where complete account stands at the provider, within
// probeTimeout, and reports whether its sync should start, as outcomeOf
// says. ctx carries the pass's budget. An account found quiet is confirmed
// as synced when the provider answered, under ctx; a confirmation that
// fails or that ctx cuts short is logged and skipped.
func (s *Service) probeAccount(ctx context.Context, account DueSync) bool {
	read, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	position, err := s.position(read, account.AccountID)

	outcome := outcomeOf(account, position, err, ctx.Err())
	if outcome != probeQuiet {
		return outcome == probeMoved
	}

	// The time is read after the provider answered: the copy matched it
	// then, not when the run began.
	confirmed := Confirmed{AccountID: account.AccountID, Position: account.Position, At: s.now().UTC()}
	// A confirmation skipped holds back no other account's sync, and the next
	// minute's probe confirms the account again (package README).
	if err := s.storage.ConfirmSynced(ctx, confirmed); err != nil {
		s.logger.WarnContext(ctx, "sync confirmation skipped", "account_id", account.AccountID, "err", err)
	}
	return false
}

// rotated returns accounts starting at the one the minute of now picks,
// so each minute's probes start at another account and the ones a short
// budget leaves out differ from minute to minute.
func rotated(accounts []DueSync, now time.Time) []DueSync {
	if len(accounts) == 0 {
		return accounts
	}
	offset := int(now.Unix()/60) % len(accounts)
	return append(slices.Clone(accounts[offset:]), accounts[:offset]...)
}

// probeOutcome is what one complete account's probe found.
type probeOutcome int

const (
	// probeUnknown means the probe says nothing of the account: it
	// stopped, or the pass's budget cut the probe short.
	probeUnknown probeOutcome = iota + 1
	// probeMoved means the account's sync should start.
	probeMoved
	// probeQuiet means the account is synced: its position did not move
	// and no failure is recorded.
	probeQuiet
)

// outcomeOf returns what complete account's probe found, given the
// position read at the provider or err reading it, and budget, the error
// of the pass's budget, nil while it lasts: probeMoved when the position
// differs from the stored one or a failure is recorded, or when the
// position could not be read while no failure is recorded; probeQuiet when
// the position did not move and no failure is recorded; and probeUnknown
// when the account stopped, the budget cut the probe short, or the read
// failed for an account with a failure recorded.
func outcomeOf(account DueSync, position string, err, budget error) probeOutcome {
	switch {
	case err == nil && (position != account.Position || account.Failure != ""):
		return probeMoved
	case err == nil:
		return probeQuiet
	case errors.Is(err, errStopped), budget != nil:
		// A probe the pass's budget cut short says nothing of the account.
		return probeUnknown
	case account.Failure == "":
		// The sync's own retries decide what to record, once.
		return probeMoved
	default:
		return probeUnknown
	}
}

// position returns where account accountID stands at the provider now, or
// an error wrapping errStopped when its provider work stopped.
func (s *Service) position(ctx context.Context, accountID int64) (string, error) {
	token, err := s.accounts.Token(ctx, accountID)
	if err != nil {
		if ending := EndingOf(err); ending == EndingWait || ending == EndingGone {
			return "", errors.Join(errStopped, err)
		}
		return "", err
	}
	position, err := s.connector.Position(ctx, token)
	if err != nil {
		return "", providerFailed("read position", err)
	}
	return position, nil
}
