package session

import (
	"context"
	"sync"
	"time"

	"amplop/internal/util/memberid"
)

const (
	// manyClients is from how many clients one account must get a wrong
	// password within [attemptWindow] for the log to warn, amplop's own
	// choice: more than a member's own devices and networks come to, so it
	// is someone guessing from many addresses, whom [pairLimit] slows only
	// one address at a time.
	manyClients = 10
	// guessesRead is the most attempts at one email a count of its clients
	// reads, so the cost of one more guess does not grow with the guesses
	// before it. It must stay above (manyClients - 1) * pairLimit.Max, the
	// most attempts that fewer clients than manyClients can have: any more
	// attempts than that come from at least manyClients, so the warning
	// misses none. The rest is room to say how many clients there are.
	guessesRead = 1000
	// guessWarningInterval is how long the log stays quiet about an account
	// after a warning, amplop's own choice: an attack can last for weeks.
	guessWarningInterval = 24 * time.Hour
	// guessingTimeout bounds how long a wrong password's answer waits for
	// the count, amplop's own choice: it takes milliseconds.
	guessingTimeout = 5 * time.Second
)

// Guessing is how many clients recently gave a wrong password for one email,
// and the account with that email.
type Guessing struct {
	Clients int64       // among the attempts [Storage.ReadGuessing] read; can be too low when more count
	UserID  memberid.ID // the zero ID for none
}

// guessWarnings is when the log last warned about each account, in this
// process. It holds existing accounts only, so it stays small.
type guessWarnings struct {
	mu     sync.Mutex
	warned map[memberid.ID]time.Time
}

// due reports whether a warning about userID is due at now, and if so counts
// it as given.
func (w *guessWarnings) due(userID memberid.ID, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if last, ok := w.warned[userID]; ok && now.Sub(last) < guessWarningInterval {
		return false
	}
	w.warned[userID] = now
	return true
}

// warnGuessing logs a warning when the account with email got a wrong
// password from many clients, at most once a day for each account. It
// refuses nobody.
//
// DESIGN: amplop refuses no one by a count of an account's wrong passwords
// from all clients together, because any stranger could fill it and keep the
// member out of their mail. So the operator is told instead, and can ask the
// member to turn on two-factor authentication. The memory is this process's,
// so each copy warns by itself, and a restart forgets.
func (s *Service) warnGuessing(ctx context.Context, email string) {
	// Counted also when the request has ended: if everyone guessing left
	// before the answer, the count would never run to its end. The bound
	// keeps a stuck database from holding the answer longer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), guessingTimeout)
	defer cancel()
	now := s.now()
	// Read for an email without an account too, so the time an answer takes
	// does not tell which emails have one.
	guessing, err := s.storage.ReadGuessing(ctx, email, now, guessesRead)
	if err != nil {
		// The sign-in has its answer, a wrong password, and that is the one
		// to give.
		s.logger.WarnContext(ctx, "wrong passwords not counted across clients", "err", err)
		return
	}
	if guessing.Clients < manyClients || guessing.UserID == (memberid.ID{}) || !s.guessWarnings.due(guessing.UserID, now) {
		return
	}
	s.logger.WarnContext(ctx, "wrong passwords for one account from many clients", "user_id", guessing.UserID, "clients", guessing.Clients)
}
