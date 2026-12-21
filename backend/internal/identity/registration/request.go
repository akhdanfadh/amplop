package registration

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/netip"
	"net/url"
	"time"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/clientprefix"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// The limits on registration requests, amplop's own choice. The two on
// one email keep an inbox from being flooded; the one on a client slows
// one visitor; the one on everyone caps the mail strangers can make
// amplop send, which protects its sender's reputation.
const (
	MaxBurstEmails      = 3 // emails to one address in any BurstWindow
	BurstWindow         = time.Hour
	MaxDailyEmails      = 5 // emails to one address in any DailyWindow
	DailyWindow         = 24 * time.Hour
	MaxClientRequests   = 10 // requests from one client in any ClientWindow
	ClientWindow        = 15 * time.Minute
	MaxInstanceRequests = 50 // requests from everyone in any InstanceWindow
	InstanceWindow      = time.Hour
)

// The limits above, as [attemptlimit.Wait] counts them.
var (
	emailShortLimit = attemptlimit.Limit{Window: BurstWindow, Max: MaxBurstEmails}
	emailLongLimit  = attemptlimit.Limit{Window: DailyWindow, Max: MaxDailyEmails}
	clientLimit     = attemptlimit.Limit{Window: ClientWindow, Max: MaxClientRequests}
	instanceLimit   = attemptlimit.Limit{Window: InstanceWindow, Max: MaxInstanceRequests}
)

// attemptRetention is the longest window, so dropping older attempts loses
// no count.
const attemptRetention = max(BurstWindow, DailyWindow, ClientWindow, InstanceWindow)

const (
	linkPurpose   = "registration link"
	linkSubject   = "Create your amplop account"
	noticePurpose = "registration notice"
	noticeSubject = "Your email address already has an amplop account"
)

var (
	// ErrClosed means visitors cannot register now: a request is refused
	// while it is closed or paused, a completion only while it is closed.
	ErrClosed = errors.New("registration is not open")
	// ErrThrottled means the client, or everyone together, has asked for too
	// many registration emails recently.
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

// Attempt is one accepted registration request, counted toward the limits.
type Attempt struct {
	Email        string
	ClientPrefix string // the client, as [clientprefix.Parse] counts it
	Outcome      Outcome
	CreatedAt    time.Time
}

// Link is a saved registration link without its secret.
type Link struct {
	TokenHash [sha256.Size]byte
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// RequestState is what requestStorage.RequestRegistration reads under its
// lock.
type RequestState struct {
	Registration  Record
	AccountExists bool      // an account has the requested email
	Attempts      []Attempt // every attempt kept, from every client
}

// RequestChange is the attempt to record and the link to save, nil unless
// the attempt's outcome is [OutcomeLink].
type RequestChange struct {
	Attempt Attempt
	Link    *Link
}

// requestStorage records registration requests.
type requestStorage interface {
	// ReadRegistration returns the saved state, without a lock.
	ReadRegistration(ctx context.Context) (Record, error)

	// RequestRegistration serializes every registration request, deletes
	// attempts created at or before since, reads the [RequestState] for
	// email, and calls create. If create succeeds, it records the attempt
	// and saves the link, both in one transaction. An error from create
	// rolls back and is returned unchanged.
	RequestRegistration(ctx context.Context, email string, since time.Time, create func(RequestState) (RequestChange, error)) error
}

type mailer interface {
	Send(ctx context.Context, outgoing systememail.Outgoing) (int64, error)
}

// Requests answers visitors' registration requests by email.
type Requests struct {
	storage   requestStorage
	mailer    mailer
	publicURL *url.URL
	now       func() time.Time
	logger    *slog.Logger
}

// NewRequests returns [Requests] given storage, the [systememail.Service] that
// sends, the public URL links start with, a clock, and the logger that warns
// when the limit on everyone refuses a request.
func NewRequests(storage requestStorage, mailer mailer, publicURL *url.URL, now func() time.Time, logger *slog.Logger) *Requests {
	return &Requests{storage: storage, mailer: mailer, publicURL: publicURL, now: now, logger: logger}
}

// Send answers a request to register email from client. A new email gets a
// registration link; an email with an account gets a notice instead; an
// email at its limit gets nothing. When every send succeeds, all three
// return nil, so the caller cannot tell them apart. It returns
// [emailaddress.ErrInvalid] for an invalid email, [ErrClosed] unless
// registration is open, and an [*attemptlimit.Error] wrapping [ErrThrottled]
// for a client or instance over its limit, all without recording or sending
// anything, and the error from [systememail.Service.Send] after recording.
//
// DESIGN: Two differences remain, and amplop accepts both. A skipped request
// returns sooner than one that sends. While mail fails, a skipped request
// still returns nil where the others return the send's error. Either hints
// that an email was asked for recently, never that it has an account.
func (r *Requests) Send(ctx context.Context, email string, client netip.Addr) error {
	// 1. Refuse an invalid email or client address before any storage.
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
	record, err := r.storage.ReadRegistration(ctx)
	if err != nil {
		return err
	}
	if statusOf(record) != StatusOpen {
		return ErrClosed
	}

	// 3. Under the lock, decide and record the attempt: a link, a notice,
	// or a skip.
	secret, hash := randomsecret.New()
	var change RequestChange
	var everyoneWait time.Duration
	since := r.now().UTC().Add(-attemptRetention)
	err = r.storage.RequestRegistration(ctx, email, since, func(state RequestState) (RequestChange, error) {
		// Read under the lock, so a request that waited counts from now.
		now := r.now().UTC()
		// An administrator may have closed it while this request waited.
		if statusOf(state.Registration) != StatusOpen {
			return RequestChange{}, ErrClosed
		}

		var fromClient, fromAll, toEmail []time.Time
		for _, attempt := range state.Attempts {
			fromAll = append(fromAll, attempt.CreatedAt)
			if attempt.ClientPrefix == clientPrefix {
				fromClient = append(fromClient, attempt.CreatedAt)
			}
			// Skipped requests sent nothing. Counting them would let anyone keep an
			// email locked out for as long as they kept asking.
			if attempt.Email == email && attempt.Outcome != OutcomeSkipped {
				toEmail = append(toEmail, attempt.CreatedAt)
			}
		}
		// These limits come before the email's own, so a refusal never
		// depends on the email asked for.
		everyoneWait = attemptlimit.Wait(fromAll, now, instanceLimit)
		if wait := max(attemptlimit.Wait(fromClient, now, clientLimit), everyoneWait); wait > 0 {
			return RequestChange{}, &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
		}

		change = RequestChange{
			Attempt: Attempt{Email: email, ClientPrefix: clientPrefix, Outcome: OutcomeLink, CreatedAt: now},
		}
		switch {
		case attemptlimit.Wait(toEmail, now, emailShortLimit, emailLongLimit) > 0:
			change.Attempt.Outcome = OutcomeSkipped
		case state.AccountExists:
			change.Attempt.Outcome = OutcomeNotice
		default:
			change.Link = &Link{TokenHash: hash, Email: email, CreatedAt: now, ExpiresAt: now.Add(LinkLifetime)}
		}
		return change, nil
	})
	// A full limit on everyone refuses every visitor, and may be someone
	// keeping it full; nothing else tells an administrator.
	if errors.Is(err, ErrThrottled) && everyoneWait > 0 {
		r.logger.WarnContext(ctx, "registration limit on everyone reached", "wait", everyoneWait)
	}
	if err != nil {
		return err
	}

	// 4. Send what the attempt recorded, after it commits.
	switch change.Attempt.Outcome {
	case OutcomeSkipped:
		return nil
	case OutcomeNotice:
		_, err = r.mailer.Send(ctx, systememail.Outgoing{Purpose: noticePurpose, To: email, Subject: noticeSubject, Body: r.noticeBody()})
		return err
	}
	// A failed send keeps its link: a timed-out message may still arrive, and
	// no one else holds the secret.
	_, err = r.mailer.Send(ctx, systememail.Outgoing{Purpose: linkPurpose, To: email, Subject: linkSubject, Body: r.linkBody(secret), Private: true})
	return err
}

// linkBody returns the plain-text email that carries secret in its link.
func (r *Requests) linkBody(secret sensitive.Text) sensitive.Text {
	link := *r.publicURL
	link.Path = "/register/complete"
	// The secret goes in the fragment, which browsers never send to a
	// server, so it stays out of request logs, proxies, and Referer headers.
	// The web app finds it by the name secret= and takes it out of the
	// address at start, leaving any other fragment.
	link.Fragment = "secret=" + secret.Reveal()
	return sensitive.NewText("Someone asked to create an account on amplop at " + r.publicURL.String() + " with this email address.\n\n" +
		"To create it, open this link and choose a password:\n\n" +
		link.String() + "\n\n" +
		"The link expires in 24 hours. If you didn't ask for this, you can ignore this email. No account is created unless the link is used.\n")
}

// noticeBody returns the plain-text email telling an account's owner that
// someone tried to register their email.
func (r *Requests) noticeBody() sensitive.Text {
	signIn := *r.publicURL
	signIn.Path = "/sign-in"
	return sensitive.NewText("Someone asked to create an account on amplop at " + r.publicURL.String() + " with this email address. " +
		"You already have an account there, so no new one was created.\n\n" +
		"To use your account, sign in here:\n\n" +
		signIn.String() + "\n\n" +
		"If you didn't ask for this, you can ignore this email. Your account has not changed.\n")
}
