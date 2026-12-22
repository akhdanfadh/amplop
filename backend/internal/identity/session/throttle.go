package session

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/clientprefix"
)

const attemptWindow = 15 * time.Minute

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
// and returns its ID, or an [*attemptlimit.Error] wrapping [ErrThrottled]
// when the client's limit is reached. Only the client limit applies: a
// setup attempt has no email.
func (s *Service) ReserveSetupAttempt(ctx context.Context, addr netip.Addr) (int64, error) {
	return s.reserveAttempt(ctx, nil, addr)
}

// ClearAttempt removes the attempt with id, which
// [Service.ReserveSetupAttempt] returned, once setup succeeded: only
// failures count.
func (s *Service) ClearAttempt(ctx context.Context, id int64) error {
	return s.storage.DeleteAttempt(ctx, id)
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
