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
//
// Anyone who types a member's address can use up its link limits: no more
// links go there for the rest of the window. Each link works for
// [LinkLifetime], so the member can be without one for most of a day. That is
// accepted because without the limit anyone could flood the inbox. The
// password still works unless it has expired, and amplop clear-limits frees
// the limit.
//
// One person can use up the client limit for everyone behind the same
// address, who can ask from another network.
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

	// linkLimits are both link limits: what judges a link also says how long
	// it counts, so no limit can miss a link that expired too early.
	linkLimits = []attemptlimit.Limit{linkBurstLimit, linkDailyLimit}
)

var (
	// ErrThrottled means the client has asked for too many reset links
	// recently.
	ErrThrottled = errors.New("password reset requests throttled")
)

// Request accepts a request from client for a reset link to email and
// returns nil, the same for every address. Once it records the attempt, a
// background job, which it does not wait for, sends a link if email belongs
// to an active account with a verified email under its limits, and nothing
// otherwise. It returns [emailaddress.ErrInvalid] for an invalid email,
// [maintenance.ErrActive] while amplop is under maintenance, and an
// [*attemptlimit.Error] wrapping [ErrThrottled] for a client over its limit,
// all without recording anything, and storage's error if recording fails.
//
// DESIGN: while amplop is under maintenance, administrators are refused too,
// so the answer is the same for every address; amplop recover-admin lets an
// administrator back in.
//
// DESIGN: before it returns, Request does the same work for every address:
// it records the attempt, looks up the account's ID, and saves the job,
// whether or not an account has the email. Everything that differs, such
// as checking the account and sending, runs in the job, so the answer and
// its timing are nearly the same for every address, the lookup costing a
// few microseconds more when it finds a row; OWASP's Forgot Password Cheat
// Sheet asks for that. The link limits are silent for the same reason:
// past them, nothing is sent and the answer does not change.
func (s *Service) Request(ctx context.Context, email string, client netip.Addr) error {
	// 1. Refuse an invalid email or client address before any storage.
	email, err := emailaddress.Parse(email)
	if err != nil {
		return err
	}
	prefix, err := clientprefix.Parse(client)
	if err != nil {
		return err
	}

	// 2. Refuse every address alike while amplop is under maintenance, before
	// step 3 records anything.
	if err := s.maintenance.CheckEnded(ctx); err != nil {
		return err
	}

	// 3. Under the client's lock, check its limit, record the attempt, and save
	// the job that sends its link.
	return s.storage.RecordPasswordResetRequest(ctx, prefix.String(), email, s.now(), func(times []time.Time) (attemptlimit.Span, error) {
		// Read under the lock, so a request that waited counts from now.
		now := s.now()
		if wait := attemptlimit.Wait(times, now, clientLimit); wait > 0 {
			return attemptlimit.Span{}, &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
		}
		return attemptlimit.NewSpan(now, clientLimit), nil
	})
}
