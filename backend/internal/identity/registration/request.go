package registration

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/netip"
	"time"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/clientprefix"
	"amplop/internal/util/duration"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// The limits on registration requests, amplop's own choice. The two on
// one email keep an inbox from being flooded; the one on everyone caps the
// mail strangers can make amplop send, which protects its sender's
// reputation.
//
// Anyone who types an address can use up its two limits: no more emails go
// there for the rest of the window, but the links already in the inbox work
// for [LinkLifetime]. One visitor with many addresses can use up everyone's,
// which refuses all visitors for up to an hour. That is accepted because the
// alternative is unlimited mail to strangers. The log names who is refused,
// not who used the limit up; amplop clear-limits frees it.
const (
	MaxBurstEmails    = 3 // emails to one address in any BurstWindow
	BurstWindow       = time.Hour
	MaxDailyEmails    = 5 // emails to one address in any DailyWindow
	DailyWindow       = 24 * time.Hour
	MaxInstanceEmails = 50 // emails to everyone in any InstanceWindow
	InstanceWindow    = time.Hour
)

// The limits above, as [attemptlimit.Wait] counts them.
var (
	emailShortLimit = attemptlimit.Limit{Window: BurstWindow, Max: MaxBurstEmails}
	emailLongLimit  = attemptlimit.Limit{Window: DailyWindow, Max: MaxDailyEmails}
	instanceLimit   = attemptlimit.Limit{Window: InstanceWindow, Max: MaxInstanceEmails}
)

const (
	linkPurpose   = "registration link"
	linkSubject   = "Create your amplop account"
	noticePurpose = "registration notice"
	noticeSubject = "Your email address already has an amplop account"

	// skippedLogText is what the log says of a skipped request.
	skippedLogText = "skipped: the address is over its limits"
)

var (
	// ErrClosed means visitors cannot register now: a request is refused
	// while it is closed or paused, a completion only while it is closed, and
	// both while amplop is under maintenance.
	ErrClosed = errors.New("registration is not open")
	// ErrThrottled means everyone together has asked for too many registration
	// emails recently.
	ErrThrottled = errors.New("registration requests throttled")
)

// Outcome is what an accepted registration request sent.
type Outcome string

// The outcomes, each with what was sent and to whom.
const (
	OutcomeLink    Outcome = "link"    // a registration link, to an email without an account
	OutcomeNotice  Outcome = "notice"  // a notice, to an email that has an account
	OutcomeSkipped Outcome = "skipped" // nothing: the email reached its limit
)

// Attempt is one registration request that sends an email, counted toward
// the limits. A skipped one sends nothing, so it is none.
type Attempt struct {
	Email string // the email it was sent to
	attemptlimit.Span
}

// Link is a saved registration link without its secret.
type Link struct {
	TokenHash [sha256.Size]byte
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// RequestState is what [Storage.RequestRegistration] reads under its
// lock.
type RequestState struct {
	Registration  Record
	AccountExists bool      // an account has the requested email
	Attempts      []Attempt // every attempt that still counts
}

// RequestChange is what to send, the attempt to record, nil when the outcome
// is [OutcomeSkipped], and the link to save, nil unless it is [OutcomeLink].
type RequestChange struct {
	Outcome Outcome
	Attempt *Attempt
	Link    *Link
}

// Request answers a request to register email from client. A new email gets a
// registration link; an email with an account gets a notice instead; an
// email at its limit gets nothing. When every send succeeds, all three
// return nil, so the caller cannot tell them apart. It returns
// [emailaddress.ErrInvalid] for an invalid email, [ErrClosed] unless
// registration is open and amplop is not under maintenance, and an
// [*attemptlimit.Error] wrapping [ErrThrottled] when everyone together is
// over the limit, all without recording or sending anything, and the error
// from [systememail.Service.Send] after recording.
//
// DESIGN: A visitor gives only an email here; the password comes in
// [Service.Complete], after they follow the emailed link. So no one chooses
// the password of an email they do not control, and no half-made account
// ever exists.
//
// DESIGN: Three differences remain, and amplop accepts them. A skipped
// request returns sooner than one that sends. While mail fails, a skipped
// request still returns nil where the others return the send's error. A
// skipped request does not count toward the limit on everyone. Each hints
// that an email was asked for recently, never that it has an account.
func (s *Service) Request(ctx context.Context, email string, client netip.Addr) error {
	// 1. Refuse an invalid email or client address before any storage. The
	// email counts exactly as Parse returns it: kate+news@example.org and
	// kate@example.org are two emails. Folding them would need each
	// provider's rules and could hand an account to the wrong person.
	email, err := emailaddress.Parse(email)
	if err != nil {
		return err
	}
	prefix, err := clientprefix.Parse(client)
	if err != nil {
		return err
	}
	clientPrefix := prefix.String()

	// 2. Refuse a closed registration before the lock every request shares.
	// Closed is the default, and queued requests would hold connections
	// other routes need.
	// Nobody can register while amplop is under maintenance either.
	available, err := s.Available(ctx)
	if err != nil {
		return err
	}
	if !available {
		return ErrClosed
	}

	// 3. Under the lock, decide: a link or a notice, whose attempt is
	// recorded, or a skip.
	secret, hash := randomsecret.New()
	var change RequestChange
	var emailWait time.Duration
	err = s.storage.RequestRegistration(ctx, email, s.now(), func(state RequestState) (RequestChange, error) {
		// Read under the lock, so a request that waited counts from now.
		now := s.now()
		// An administrator may have closed it while this request waited.
		if statusOf(state.Registration) != StatusOpen {
			return RequestChange{}, ErrClosed
		}

		var fromAll, toEmail []time.Time
		for _, attempt := range state.Attempts {
			fromAll = append(fromAll, attempt.CreatedAt)
			if attempt.Email == email {
				toEmail = append(toEmail, attempt.CreatedAt)
			}
		}
		// The limit on everyone comes before the email's own, so a refusal
		// never depends on the email asked for.
		if wait := attemptlimit.Wait(fromAll, now, instanceLimit); wait > 0 {
			return RequestChange{}, &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
		}
		// Counting a skipped request would let anyone keep an email, or
		// everyone, locked out with requests that send no mail.
		emailWait = attemptlimit.Wait(toEmail, now, emailShortLimit, emailLongLimit)
		if emailWait > 0 {
			change = RequestChange{Outcome: OutcomeSkipped}
			return change, nil
		}

		change = RequestChange{
			Outcome: OutcomeLink,
			Attempt: &Attempt{Email: email, Span: attemptlimit.NewSpan(now, emailShortLimit, emailLongLimit, instanceLimit)},
		}
		switch {
		// A deactivated account gets the notice too: the answer must not
		// depend on the account's state.
		case state.AccountExists:
			change.Outcome = OutcomeNotice
		default:
			change.Link = &Link{TokenHash: hash, Email: email, CreatedAt: now, ExpiresAt: now.Add(LinkLifetime)}
		}
		return change, nil
	})
	if err != nil {
		return err
	}

	// 4. Send what step 3 decided, after its attempt commits. Settings saved
	// since the lock above still carry it: the visitor asked for this mail,
	// so it is not sent with Outgoing.RequireTested, and refusing now would
	// leave a link saved and counted but never sent.
	//
	// Each that succeeds gets the visitor the same answer; the log, which
	// names no address, says which it was.
	var outgoing systememail.Outgoing
	var sent string
	switch change.Outcome {
	case OutcomeSkipped:
		s.logger.InfoContext(ctx, "registration email", "outcome", skippedLogText, "wait", emailWait, "client", clientPrefix)
		return nil
	case OutcomeNotice:
		outgoing = systememail.Outgoing{Purpose: noticePurpose, To: email, Subject: noticeSubject, Body: s.noticeBody()}
		sent = "sent: a notice, as the address has an account"
	case OutcomeLink:
		// A failed send keeps its link: a timed-out message may still
		// arrive, and no one else holds the secret.
		outgoing = systememail.Outgoing{Purpose: linkPurpose, To: email, Subject: linkSubject, Body: s.linkBody(secret), Private: true}
		sent = "sent: a link"
	}
	// A failed send has its line from the mail service, or gets one as the
	// request's error.
	if _, err := s.mail.Send(ctx, outgoing); err != nil {
		return err
	}
	s.logger.InfoContext(ctx, "registration email", "outcome", sent)
	return nil
}

// Available reports whether visitors can ask for a registration link now:
// registration is open, not paused, and amplop is not under maintenance.
func (s *Service) Available(ctx context.Context) (bool, error) {
	record, err := s.storage.ReadRegistration(ctx)
	if err != nil {
		return false, err
	}
	if statusOf(record) != StatusOpen {
		return false, nil
	}
	active, err := s.maintenance.Active(ctx)
	if err != nil {
		return false, err
	}
	return !active, nil
}

// linkBody returns the plain-text email that carries secret in its link.
func (s *Service) linkBody(secret sensitive.Text) sensitive.Text {
	link := *s.publicURL
	link.Path = "/register/complete"
	// The secret goes in the fragment, which browsers never send to a
	// server, so it stays out of request logs, proxies, and Referer headers.
	// The web app finds it by the name secret= and takes it out of the
	// address at start, leaving any other fragment.
	link.Fragment = "secret=" + secret.Reveal()
	return sensitive.NewText("Someone asked to create an account on amplop at " + s.publicURL.String() + " with this email address.\n\n" +
		"To create it, open this link and choose a password:\n\n" +
		link.String() + "\n\n" +
		"The link expires in " + duration.Words(LinkLifetime) + ". If you didn't ask for this, you can ignore this email. No account is created unless the link is used.\n")
}

// noticeBody returns the plain-text email telling an account's owner that
// someone tried to register their email.
func (s *Service) noticeBody() sensitive.Text {
	signIn := *s.publicURL
	signIn.Path = "/sign-in"
	// The form also opens where this browser is signed in to another account.
	signIn.RawQuery = "prompt=login"
	return sensitive.NewText("Someone asked to create an account on amplop at " + s.publicURL.String() + " with this email address. " +
		"You already have an account there, so no new one was created.\n\n" +
		"To use your account, sign in here:\n\n" +
		signIn.String() + "\n\n" +
		"If you didn't ask for this, you can ignore this email. Your account has not changed.\n")
}
