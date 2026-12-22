package mailsync

import (
	"errors"
	"fmt"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider"
)

// errProvider marks an error from a [Connector] call.
var errProvider = errors.New("provider failed")

// providerFailed returns err, from the provider call what, marked as the
// provider's.
func providerFailed(what string, err error) error {
	return fmt.Errorf("%w: %s: %w", errProvider, what, err)
}

// Ending is how an error from a step of a full sync or a poll ends the
// sync.
type Ending int

const (
	// EndingRetry means trying the step again may succeed: the provider or
	// amplop failed. Past its retries, the sync fails with [FailureOf].
	EndingRetry Ending = iota + 1
	// EndingWait means the sync waits for the member: the account needs
	// reconnecting, or its member is deactivated. [Service.WaitFullSync]
	// records it for a full sync; a poll records nothing.
	EndingWait
	// EndingGone means nothing is left to record: the account was
	// disconnected, or the sync was superseded.
	EndingGone
	// EndingFail means trying again cannot help, so the sync fails now with
	// [FailureOf], e.g. on a refresh token no key opens.
	EndingFail
	// EndingResync means the provider no longer keeps the changes a poll
	// asked for, so only a full sync brings the copy current.
	EndingResync
)

// EndingOf returns how err, from a step of a full sync or a poll, ends the
// sync.
func EndingOf(err error) Ending {
	switch {
	case errors.Is(err, connectedaccount.ErrNeedsReconnect), errors.Is(err, connectedaccount.ErrDeactivated):
		return EndingWait
	case errors.Is(err, connectedaccount.ErrNotFound), errors.Is(err, ErrNotFound), errors.Is(err, ErrSuperseded):
		return EndingGone
	case errors.Is(err, connectedaccount.ErrTokenUnreadable):
		return EndingFail
	case errors.Is(err, ErrPositionExpired):
		return EndingResync
	default:
		return EndingRetry
	}
}

// FailureOf returns the [Failure] err, from a step of a full sync or a
// poll, records.
func FailureOf(err error) Failure {
	switch {
	case errors.Is(err, connectedaccount.ErrTokenUnreadable):
		return FailureTokenUnreadable
	case errors.Is(err, errProvider), errors.Is(err, provider.ErrBusy), errors.Is(err, connectedaccount.ErrRefreshFailed):
		return FailureProvider
	default:
		return FailureInternal
	}
}

// endedQuietly returns err, from recording how a sync ended, unless it
// says nothing is left to record: [ErrSuperseded], as a newer sync took
// over, or [ErrNotFound], as the account went.
func endedQuietly(err error) error {
	if errors.Is(err, ErrSuperseded) || errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
