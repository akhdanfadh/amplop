package session

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/clientprefix"
	"amplop/internal/util/emailaddress"
)

const attemptWindow = 15 * time.Minute

var (
	// pairLimit counts one email from one client.
	pairLimit = attemptlimit.Limit{Window: attemptWindow, Max: 5}
	// clientLimit counts every email, and setup, from one client: an IPv4
	// address or an IPv6 /64, as [clientprefix.Of] counts it.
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

// AttemptStorage stores sign-in and setup attempts.
// Reservations for one client must be serialized across API instances.
type AttemptStorage interface {
	// ReserveAttempt saves an attempt and returns its ID if check accepts it.
	// It removes rows created at or before cutoff, then calls check with the
	// client's remaining rows. A check error saves nothing.
	ReserveAttempt(ctx context.Context, attempt Attempt, cutoff time.Time, check func([]Attempt) error) (int64, error)

	// DeleteAttempt removes an attempt by ID. A missing ID is harmless.
	DeleteAttempt(ctx context.Context, id int64) error
}

// Throttle is the failure limiter for sign-in and first-admin setup.
// Pending checks count as failures until [Throttle.Succeed] removes them.
type Throttle struct {
	storage AttemptStorage
	now     func() time.Time
}

// NewThrottle creates a failure limiter using storage and the given clock.
func NewThrottle(storage AttemptStorage, now func() time.Time) *Throttle {
	return &Throttle{storage: storage, now: now}
}

// Begin reserves a sign-in attempt for email from addr and returns its ID if
// the limits allow it. Call it before checking the password. Leave the row on
// failure. It returns [emailaddress.ErrInvalid] for an invalid email, and an
// [*attemptlimit.Error] wrapping [ErrThrottled] when a limit is reached.
func (t *Throttle) Begin(ctx context.Context, email string, addr netip.Addr) (int64, error) {
	key, err := emailaddress.Parse(email)
	if err != nil {
		return 0, err
	}
	return t.begin(ctx, &key, addr)
}

// BeginSetup reserves a setup attempt and returns its ID, or an
// [*attemptlimit.Error] wrapping [ErrThrottled] when the limit is reached.
// Only the client limit applies; setup attempts have no email key.
func (t *Throttle) BeginSetup(ctx context.Context, addr netip.Addr) (int64, error) {
	return t.begin(ctx, nil, addr)
}

// Succeed removes the reservation for a successful sign-in or setup attempt.
func (t *Throttle) Succeed(ctx context.Context, id int64) error {
	return t.storage.DeleteAttempt(ctx, id)
}

// begin reserves an attempt and checks the limits that apply to it.
func (t *Throttle) begin(ctx context.Context, email *string, addr netip.Addr) (int64, error) {
	// 1. Refuse an invalid address before storage.
	if !addr.IsValid() {
		return 0, errors.New("invalid client address")
	}

	// 2. Reserve the attempt if the earlier ones from the client, and for
	// the email, leave room.
	now := t.now().UTC()
	cutoff := now.Add(-attemptWindow)
	attempt := Attempt{Email: email, ClientPrefix: clientprefix.Of(addr).String(), CreatedAt: now}
	return t.storage.ReserveAttempt(ctx, attempt, cutoff, func(rows []Attempt) error {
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
