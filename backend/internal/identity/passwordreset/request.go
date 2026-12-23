package passwordreset

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/clientprefix"
	"amplop/internal/util/emailaddress"
)

// The limits, amplop's own choice. The link limits keep one inbox from
// being flooded; the client limit slows one visitor.
const (
	MaxBurstLinks     = 3 // links to one account in any BurstWindow
	BurstWindow       = time.Hour
	MaxDailyLinks     = 5 // links to one account in any DailyWindow
	DailyWindow       = 24 * time.Hour
	MaxClientRequests = 10 // requests from one client in any ClientWindow
	ClientWindow      = 15 * time.Minute
)

var (
	linkBurstLimit = attemptlimit.Limit{Window: BurstWindow, Max: MaxBurstLinks}
	linkDailyLimit = attemptlimit.Limit{Window: DailyWindow, Max: MaxDailyLinks}
	clientLimit    = attemptlimit.Limit{Window: ClientWindow, Max: MaxClientRequests}
)

// attemptRetention is the longest window, so dropping older attempts loses
// no count.
const attemptRetention = max(BurstWindow, DailyWindow, ClientWindow)

var (
	// ErrThrottled means the client has asked for too many reset links
	// recently.
	ErrThrottled = errors.New("password reset requests throttled")
)

// requestStorage records reset requests.
type requestStorage interface {
	// RecordPasswordResetRequest serializes the requests of client, an
	// IPv4 address or an IPv6 /64 written as a prefix, and calls check with
	// the times of client's requests after since. If check succeeds, it
	// records an attempt from client at the time check returns, looks up
	// the ID of the account with email, if any, and saves the job that
	// sends that account a link, all in one transaction and the same work
	// for every email. An error from check rolls back and is returned
	// unchanged.
	RecordPasswordResetRequest(ctx context.Context, client, email string, since time.Time, check func([]time.Time) (time.Time, error)) error
}

// Requests answers requests for reset links.
type Requests struct {
	storage requestStorage
	now     func() time.Time
}

// NewRequests returns [Requests] given storage and a clock.
func NewRequests(storage requestStorage, now func() time.Time) *Requests {
	return &Requests{storage: storage, now: now}
}

// Request accepts a request from client for a reset link to email and
// returns nil, the same for every address. Once it records the attempt, a
// background job, which it does not wait for, sends a link if email belongs
// to an active account with a verified email under its limits, and nothing
// otherwise. It returns [emailaddress.ErrInvalid] for an invalid email, and
// an [*attemptlimit.Error] wrapping [ErrThrottled] for a client over its
// limit, both without recording anything, and storage's error if recording
// fails.
//
// DESIGN: before it returns, Request does the same work for every address:
// it records the attempt, looks up the account's ID, and saves the job,
// whether or not an account has the email. Everything that differs, such
// as checking the account and sending, runs in the job, so the answer and
// its timing are nearly the same for every address, the lookup costing a
// few microseconds more when it finds a row; OWASP's Forgot Password Cheat
// Sheet asks for that. The link limits are silent for the same reason:
// past them, nothing is sent and the answer does not change.
func (r *Requests) Request(ctx context.Context, email string, client netip.Addr) error {
	// 1. Refuse what needs no storage: a malformed email or no client.
	email, err := emailaddress.Parse(email)
	if err != nil {
		return err
	}
	prefix, err := clientprefix.Parse(client)
	if err != nil {
		return err
	}

	// 2. Under the client's lock, check its limit, record the attempt, and
	// save the job that sends its link.
	since := r.now().UTC().Add(-attemptRetention)
	return r.storage.RecordPasswordResetRequest(ctx, prefix.String(), email, since, func(times []time.Time) (time.Time, error) {
		// Read under the lock, so a request that waited counts from now.
		now := r.now().UTC()
		if wait := attemptlimit.Wait(times, now, clientLimit); wait > 0 {
			return time.Time{}, &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
		}
		return now, nil
	})
}
