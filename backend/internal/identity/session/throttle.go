package session

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/clientprefix"
)

const (
	attemptWindow = 15 * time.Minute

	// releaseTimeout bounds removing an attempt that is no failure.
	releaseTimeout = 5 * time.Second
)

var (
	// pairLimit counts one email from one client.
	pairLimit = attemptlimit.Limit{Window: attemptWindow, Max: 5}
	// clientLimit counts every email, and setup, from one client: an IPv4
	// address or an IPv6 /64, as [clientprefix.Parse] counts it.
	clientLimit = attemptlimit.Limit{Window: attemptWindow, Max: 50}
)

// ErrThrottled means an attempt exceeds the sign-in failure limits.
var ErrThrottled = errors.New("sign-in throttled")

// Attempt is a sign-in or setup attempt counted toward the failure limits.
// It is reserved before verification. Email is nil for first-admin setup.
type Attempt struct {
	Email        *string
	ClientPrefix string
	CreatedAt    time.Time
}

// ReservedAttempt names one attempt [Service.ReserveSetupAttempt] reserved.
// Only that method makes one, so [Service.ClearAttempt] removes no attempt
// its caller did not reserve.
type ReservedAttempt struct{ id int64 }

// attemptFor returns the attempt to reserve for email, nil at setup, from
// addr at now. Its client is addr's prefix as [clientprefix.Parse] counts
// it, so every address of one IPv6 /64 is one client. It returns
// [clientprefix.ErrInvalid] for an address that is no client's.
func attemptFor(email *string, addr netip.Addr, now time.Time) (Attempt, error) {
	prefix, err := clientprefix.Parse(addr)
	if err != nil {
		return Attempt{}, err
	}
	return Attempt{Email: email, ClientPrefix: prefix.String(), CreatedAt: now}, nil
}

// ReserveSetupAttempt reserves an attempt at first-admin setup from addr
// and returns it, or an [*attemptlimit.Error] wrapping [ErrThrottled] when
// the client's limit is reached. Only the client limit applies: a setup
// attempt has no email. Setup calls it before it checks the setup token.
func (s *Service) ReserveSetupAttempt(ctx context.Context, addr netip.Addr) (ReservedAttempt, error) {
	id, err := s.reserveAttempt(ctx, nil, addr)
	if err != nil {
		return ReservedAttempt{}, err
	}
	return ReservedAttempt{id: id}, nil
}

// ClearAttempt removes attempt, which [Service.ReserveSetupAttempt]
// returned. Setup calls it once it succeeded: only failures count.
func (s *Service) ClearAttempt(ctx context.Context, attempt ReservedAttempt) error {
	return s.storage.DeleteAttempt(ctx, attempt.id)
}

// reserveAttempt reserves an attempt for email, nil at setup, from addr and
// returns its ID if the limits that apply to it leave room, or an
// [*attemptlimit.Error] wrapping [ErrThrottled]. A pending attempt counts
// as a failure until it is removed.
func (s *Service) reserveAttempt(ctx context.Context, email *string, addr netip.Addr) (int64, error) {
	// 1. Refuse an invalid address before storage.
	now := s.now().UTC()
	attempt, err := attemptFor(email, addr, now)
	if err != nil {
		return 0, err
	}

	// 2. Reserve the attempt if the earlier ones from the client, and for
	// the email, leave room.
	return s.storage.ReserveAttempt(ctx, attempt, now.Add(-attemptWindow), func(rows []Attempt) error {
		var client, pair []time.Time
		for _, row := range rows {
			client = append(client, row.CreatedAt)
			if email != nil && row.Email != nil && *email == *row.Email {
				pair = append(pair, row.CreatedAt)
			}
		}
		if wait := max(attemptlimit.Wait(client, now, clientLimit), attemptlimit.Wait(pair, now, pairLimit)); wait > 0 {
			return &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
		}
		return nil
	})
}

// releaseAttempt removes the attempt with id when its request ended before
// any password was checked, so only guesses count. It logs a failure
// instead of returning it.
//
// DESIGN: the request already failed with its own error, which is the one
// to report. An attempt that cannot be removed counts until it leaves the
// window, as a wrong password would.
func (s *Service) releaseAttempt(ctx context.Context, id int64) {
	ctx, cancel := releaseContext(ctx)
	defer cancel()
	if err := s.storage.DeleteAttempt(ctx, id); err != nil {
		s.logger.WarnContext(ctx, "sign-in attempt not released", "attempt_id", id, "error", err)
	}
}

// releaseContext returns a context to remove an attempt with. It keeps
// the values of ctx, a request's, but not its end, so it is open even when
// the client has gone. It ends [releaseTimeout] from now, so a stuck
// database does not hold the request open, or when the function returned
// with it is called.
func releaseContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
}
