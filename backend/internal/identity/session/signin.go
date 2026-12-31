package session

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// RestoreExplainedFor is how long after a restore expired a password a refused
// sign-in says so. It ends, since one abandoned account would otherwise keep
// the reason for ever.
const RestoreExplainedFor = 30 * 24 * time.Hour

// ErrInvalidAfterRestore is [account.ErrInvalidCredentials] while the reason
// is worth giving: a restore expired passwords lately, so the one typed may be
// right and no longer kept.
var ErrInvalidAfterRestore = fmt.Errorf("%w, and a restore expired passwords lately", account.ErrInvalidCredentials)

// RefusalFacts are what decides the reason a refused sign-in gives.
type RefusalFacts struct {
	UnderMaintenance bool
	// RecentlyExpired says an account that is not deactivated has a password
	// that expired after the time asked about.
	RecentlyExpired bool
}

// explainRefusal returns err, how a sign-in failed, or [ErrInvalidAfterRestore]
// in place of [account.ErrInvalidCredentials] when a restore expired a password
// within [RestoreExplainedFor] and amplop is not under maintenance. It asks
// about no email, so the answer is the same for every one.
func (s *Service) explainRefusal(ctx context.Context, err error) error {
	if !errors.Is(err, account.ErrInvalidCredentials) {
		return err
	}
	facts, readErr := s.storage.ReadRefusalFacts(ctx, s.now().Add(-RestoreExplainedFor))
	if readErr != nil {
		// The sign-in has its answer, a wrong password, and that is the one to
		// give.
		s.logger.WarnContext(ctx, "cannot read whether a restore expired passwords", "err", readErr)
		return err
	}
	// Under maintenance no reset link can be asked for, which the reason asks for.
	if facts.UnderMaintenance || !facts.RecentlyExpired {
		return err
	}
	return ErrInvalidAfterRestore
}

// SignInStep identifies whether password proof completes sign-in.
type SignInStep string

// The steps after a password: sign-in is complete, or a TOTP code is
// still needed.
const (
	SignInStepComplete SignInStep = "complete"
	SignInStepTOTP     SignInStep = "totp"
)

// SignedIn is what a finished sign-in step gives the browser: the step
// that comes next, and the secret of its cookie with when that expires.
type SignedIn struct {
	Step      SignInStep
	Secret    sensitive.Text
	ExpiresAt time.Time
}

// SignInInput carries the credentials for [Service.StartSignIn], the device
// that signs in, and in Replaced the secret of the session its browser holds
// already, zero without one.
type SignInInput struct {
	Email    string
	Password sensitive.Text
	Device   Device
	Replaced sensitive.Text
}

// SignInState is the current password hash and whether it has expired, role,
// factor, and status, read with the user locked, and whether amplop is under
// maintenance, read without a lock.
type SignInState struct {
	PasswordHash    passwordhash.Hash
	PasswordExpired bool
	Role            account.Role
	Factor          *totp.Factor
	Deactivated     bool
	// UnderMaintenance is read without a lock;
	// [maintenance.Service.CheckEnded] says why that is safe.
	UnderMaintenance bool
}

// SignInChange saves exactly one of Session or Challenge, selected by Step.
type SignInChange struct {
	Step      SignInStep
	Session   State
	Expiry    Expiry
	Challenge Challenge
	Cutoff    time.Time
	// Replaced is the hash of the session that Session takes the place of,
	// whoever owns it. The zero hash, which no session has, ends none.
	Replaced [sha256.Size]byte
}

// replacedSession returns the hash of the session with secret, a request's
// session cookie, or the zero hash when secret is empty or no secret of ours.
func replacedSession(secret sensitive.Text) [sha256.Size]byte {
	hash, err := randomsecret.Hash(secret)
	if err != nil {
		return [sha256.Size]byte{}
	}
	return hash
}

// StartSignIn checks the password and chooses a session or second-factor challenge.
// The device's address also identifies the sign-in for throttling.
// The returned secret is for the browser; storage receives only its hash.
// A new session ends the one whose secret is input.Replaced, whoever owns it
// (OWASP ASVS 5.0.0, 7.2.4). A challenge ends none, for the browser is still
// signed in as before until the code is right, and neither does a refusal.
// It returns [emailaddress.ErrInvalid] for an invalid email without
// reserving a throttle attempt, [maintenance.ErrActive] for the right
// password of a member while amplop is under maintenance,
// [account.ErrDeactivated] for the right password of a deactivated account,
// [account.ErrPasswordExpired] for a member's right password that has expired,
// and [account.ErrRecoveryRequired] for an administrator's. A wrong password or
// an unknown email is [account.ErrInvalidCredentials], and for
// [RestoreExplainedFor] after a restore expired a password, outside
// maintenance, [ErrInvalidAfterRestore], which wraps it.
//
// DESIGN: the replaced session ends without a check of who owns it. Whoever
// sends its cookie can already end it by signing out, so this gives them
// nothing new.
func (s *Service) StartSignIn(ctx context.Context, input SignInInput) (SignedIn, error) {
	// 1. Refuse an invalid email before reserving an attempt.
	email, err := emailaddress.Parse(input.Email)
	if err != nil {
		return SignedIn{}, err
	}

	// 2. Check the password under the sign-in limits.
	credentials, err := s.authenticate(ctx, email, input.Password, input.Device.Addr)
	if err != nil {
		// Here and not in authenticate, which [Service.VerifyPassword] also uses
		// for a signed-in user's password.
		return SignedIn{}, s.explainRefusal(ctx, err)
	}

	// Under the user's lock, check the proof again and issue a session or a code
	// challenge.
	var result SignedIn
	replaced := replacedSession(input.Replaced)
	ended, err := s.storage.StartSignIn(ctx, credentials.User.ID, func(state SignInState) (SignInChange, error) {
		// A recovery invalidates password proof even when the plaintext is unchanged.
		if state.PasswordHash.Reveal() != credentials.PasswordHash.Reveal() {
			return SignInChange{}, account.ErrInvalidCredentials
		}
		// Checked after the password, so only someone who knows it learns
		// that the account is deactivated.
		if state.Deactivated {
			return SignInChange{}, account.ErrDeactivated
		}
		// Checked after the password, so only someone who knows it learns that
		// the account is a member's, and after the deactivation, which the
		// end of maintenance does not lift.
		if maintenance.KeepsOut(state.Role, state.UnderMaintenance) {
			return SignInChange{}, maintenance.ErrActive
		}
		// Checked after the password, so only someone who knows it learns this,
		// and before the code step: a code would open nothing.
		if state.PasswordExpired {
			// An administrator's address may never have been verified, and then
			// no link goes to it: what always works is recovery on the server.
			if state.Role == account.RoleAdmin {
				return SignInChange{}, account.ErrRecoveryRequired
			}
			return SignInChange{}, account.ErrPasswordExpired
		}

		// The current factor determines whether a second sign-in step is required.
		if factorConfirmed(state.Factor) {
			secret, challenge := newChallenge(s.now)
			result = SignedIn{Step: SignInStepTOTP, Secret: secret, ExpiresAt: challenge.ExpiresAt}
			return SignInChange{Step: result.Step, Challenge: challenge, Cutoff: s.now()}, nil
		}

		var saved State
		result, saved = s.signedIn(input.Device)
		return s.sessionChange(saved, replaced), nil
	})
	if err != nil {
		return SignedIn{}, s.explainRefusal(ctx, err)
	}
	s.logCapReached(ctx, credentials.User.ID, ended)
	return result, nil
}

// SignInFirstAdmin signs in the account userID names from device, without
// checking a password or the account's role, for first-admin setup, whose
// new administrator needs no second password entry. It returns
// [ErrNotFound] when userID has a confirmed factor. Only setup may call it,
// for the account it has just saved (#171 tracks setup saving that session
// itself).
//
// DESIGN: setup already proved the setup token and the new password, so a
// second password entry would prove nothing. If this fails after setup
// commits, the administrator still exists and signs in as usual.
func (s *Service) SignInFirstAdmin(ctx context.Context, userID memberid.ID, device Device) (SignedIn, error) {
	var result SignedIn
	// An account just saved is far from the cap, so nothing ended. No session
	// is replaced: no account existed before this one to hold a session.
	_, err := s.storage.StartSignIn(ctx, userID, func(state SignInState) (SignInChange, error) {
		// Two-factor authentication turned on since setup saved the account: a
		// session without a code would skip it.
		if factorConfirmed(state.Factor) {
			return SignInChange{}, ErrNotFound
		}
		var saved State
		result, saved = s.signedIn(device)
		return s.sessionChange(saved, [sha256.Size]byte{}), nil
	})
	if err != nil {
		return SignedIn{}, err
	}
	return result, nil
}

// VerifyPassword confirms password is user's current password, counting the
// attempt against the sign-in limits for user's email from addr, so a
// session cookie alone cannot be used to guess it. It returns
// [account.ErrInvalidCredentials] for a wrong password and an
// [*attemptlimit.Error] wrapping [ErrThrottled] when a limit is reached.
// identity's API calls it before an operation that asks for the password
// again.
func (s *Service) VerifyPassword(ctx context.Context, user account.User, password sensitive.Text, addr netip.Addr) error {
	_, err := s.authenticate(ctx, user.Email, password, addr)
	return err
}

// authenticate checks password for the account with email, as
// [emailaddress.Parse] returns it, from addr, under the sign-in limits. It
// returns the account's credentials, [account.ErrInvalidCredentials] for a
// wrong password or an unknown email, and an [*attemptlimit.Error]
// wrapping [ErrThrottled] when a limit is reached.
func (s *Service) authenticate(ctx context.Context, email string, password sensitive.Text, addr netip.Addr) (account.Credentials, error) {
	// 1. Reserve an attempt before the password hash, so a refused guess
	// costs no hash and guesses sent at once cannot pass the limit together.
	id, err := s.reserveAttempt(ctx, &email, addr)
	if err != nil {
		return account.Credentials{}, err
	}

	// 2. Check the password. A wrong one keeps the attempt, so it counts.
	credentials, err := s.accounts.Authenticate(ctx, email, password)
	if errors.Is(err, account.ErrInvalidCredentials) {
		s.warnGuessing(ctx, email)
		return account.Credentials{}, err
	}
	// Anything but a wrong password checked none, so it was no guess.
	if err != nil {
		s.releaseAttempt(ctx, id)
		return account.Credentials{}, err
	}

	// 3. Give the attempt back, even if the request ended during the hash,
	// which nothing interrupts: only failures count.
	if err := s.storage.GiveBackAttempt(ctx, id); err != nil {
		return account.Credentials{}, err
	}
	return credentials, nil
}

// signedIn issues a complete sign-in's session for a user signing in from
// device, and returns what the browser gets and the session to save.
func (s *Service) signedIn(device Device) (SignedIn, State) {
	issued := newSession(device, s.now)
	return SignedIn{Step: SignInStepComplete, Secret: issued.secret, ExpiresAt: issued.state.ExpiresAt}, issued.state
}

// capReachedMessage is the log line of a sign-in that ended sessions to keep
// [MaxSessions]. The deploy guide's table of limits tells an operator to look
// for it.
const capReachedMessage = "session cap reached"

// logCapReached logs that a sign-in of userID ended live sessions to keep
// [MaxSessions], if it ended any: nothing else tells an operator why a
// member was signed out.
func (s *Service) logCapReached(ctx context.Context, userID memberid.ID, ended int) {
	if ended > 0 {
		s.logger.InfoContext(ctx, capReachedMessage, "user_id", userID, "ended", ended)
	}
}

// sessionChange returns the change that saves the given session, ends the one
// with the hash replaced, and deletes the user's sign-in challenges and
// sessions that have expired by now.
func (s *Service) sessionChange(saved State, replaced [sha256.Size]byte) SignInChange {
	now := s.now()
	return SignInChange{Step: SignInStepComplete, Session: saved, Expiry: expiryAt(now), Cutoff: now, Replaced: replaced}
}

// factorConfirmed reports whether factor exists and is confirmed.
func factorConfirmed(factor *totp.Factor) bool {
	return factor != nil && factor.ConfirmedAt != nil
}
