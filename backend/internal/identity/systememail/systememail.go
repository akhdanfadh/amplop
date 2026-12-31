// Package systememail is the instance's own mail sender, separate from the
// mailboxes members connect: its settings, its test messages, and the sends
// of amplop's messages.
package systememail

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"uuid"

	"amplop/internal/util/emailaddress"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// Security selects how the connection to the mail server is protected.
type Security string

// The ways to protect the connection.
const (
	SecurityTLS      Security = "tls"      // TLS from the first byte, usually port 465.
	SecuritySTARTTLS Security = "starttls" // Required upgrade of a plain connection, usually port 587.

	// SecurityNone sends the whole message unencrypted and unchecked, so it
	// suits only a server on the same host or a trusted private network. It
	// takes no credentials.
	SecurityNone Security = "none"
)

// Errors for settings that cannot be saved. None includes submitted values.
var (
	ErrCleartextUsername       = errors.New("a username needs TLS or STARTTLS")
	ErrPasswordWithoutUsername = errors.New("a password needs a username")
	// ErrPasswordRequired means a username has no password: none was typed,
	// and none is saved for the same host, port, and username.
	ErrPasswordRequired = errors.New("a username needs a password")

	ErrInvalidHost     = errors.New("host contains a control character")
	ErrInvalidUsername = errors.New("username contains a control character")
	ErrInvalidPassword = errors.New("password contains a control character or is longer than 255 bytes")
	ErrInvalidFromName = errors.New("from name contains a control character")
)

// ErrSessionEnded means the session a save or a test message was asked with
// has ended.
var ErrSessionEnded = errors.New("session ended")

// maxPasswordBytes is the longest password every SASL PLAIN server accepts.
const maxPasswordBytes = 255

// HTTP validation rejects these first; they guard other callers.
var (
	errSecurity = errors.New("unknown security mode")
	errPort     = errors.New("port is outside 1 to 65535")
)

// Input is the settings an administrator saves. An empty Password keeps the
// stored one if host, port, and username are unchanged; an empty Username
// removes both.
type Input struct {
	Server
	Password    sensitive.Text
	FromAddress string
	FromName    string
}

// Settings is the saved configuration as shown to administrators. The
// password is write-only, so only whether one is stored is reported.
type Settings struct {
	Server
	HasPassword bool
	FromAddress string
	FromName    string
	TestedAt    *time.Time // nil: the current settings have not passed a test, or no longer would
	SavedAt     time.Time
	// SavedByEmail is the address of the administrator whose account saved
	// the settings.
	SavedByEmail string
	// ChangeShownUntil is until when every administrator is told that these
	// settings replaced others; nil: they are not told.
	ChangeShownUntil *time.Time
}

// Record is the saved configuration, or one a save replaced, then without
// what [Storage] sets on a save. Username is empty, and Password the zero
// value, when the server needs no sign-in. [Storage] sets TestedAt, Revision,
// SavedAt, and SavedByEmail: a save clears TestedAt, sets Revision to one more
// than that of the settings it replaces, or to 1 when it replaces none, and
// takes the other two from the [Change] and its actor, ignoring the Record's
// values.
type Record struct {
	Server
	Password     encryption.Sealed
	FromAddress  string
	FromName     string
	TestedAt     *time.Time
	Revision     int64
	SavedAt      time.Time
	SavedByEmail string
}

// ReplacedPassword is the sealed password of settings a save replaced, and the
// server it signs in to.
type ReplacedPassword struct {
	Server
	Password encryption.Sealed
}

// Change is what [Storage.UpdateSystemEmail] saves: the record, and when
// the administrator saved it, which the record and the audit event keep.
type Change struct {
	Record Record
	At     time.Time
}

// Service reads and saves the settings, sends amplop's messages with them,
// sends test messages, and tells the administrators, through the settings a
// save replaced, of that save.
type Service struct {
	storage   Storage
	keys      *encryption.Keyring
	sender    Sender
	publicURL *url.URL
	now       func() time.Time
	logger    *slog.Logger
}

// New returns a [Service] that keeps the settings in storage, seals and
// opens the password with keys, delivers each message through sender, names
// amplop by publicURL in its change notices, dates saves and passed tests and
// counts test messages by now, and logs failed sends and unreadable settings
// to logger.
func New(storage Storage, keys *encryption.Keyring, sender Sender, publicURL *url.URL, now func() time.Time, logger *slog.Logger) *Service {
	return &Service{storage: storage, keys: keys, sender: sender, publicURL: publicURL, now: now, logger: logger}
}

// Settings returns the saved settings, nil when none are saved.
func (s *Service) Settings(ctx context.Context) (*Settings, error) {
	record, err := s.storage.ReadSystemEmail(ctx)
	if err != nil || record == nil {
		return nil, err
	}
	settings := settingsOf(*record, s.now())
	return &settings, nil
}

// StoredSecrets returns the saved password, if there is one, and the
// passwords of the kept replacements, for a check of the keys. It returns the
// storage's error.
func (s *Service) StoredSecrets(ctx context.Context) ([]encryption.StoredSecret, error) {
	// 1. Read the settings before the replacements. A save between the two
	// moves a password from the first to the second: this order counts it
	// twice, the other not at all.
	record, err := s.storage.ReadSystemEmail(ctx)
	if err != nil {
		return nil, err
	}
	var secrets []encryption.StoredSecret
	if record != nil && !record.Password.IsZero() {
		secrets = append(secrets, encryption.StoredSecret{Kind: "system email password", Owner: passwordOwner(record.Server), Sealed: record.Password})
	}

	// 2. List the replacements' passwords.
	passwords, err := s.storage.ListSystemEmailReplacementPasswords(ctx)
	if err != nil {
		return nil, err
	}
	for _, replaced := range passwords {
		secrets = append(secrets, encryption.StoredSecret{Kind: "replaced system email passwords", Owner: passwordOwner(replaced.Server), Sealed: replaced.Password})
	}
	return secrets, nil
}

// MarkUntestedIfUnreadable clears the tested time of the saved settings if no
// key opens their password, as the first [Service.Send] with them would, and
// logs a warning. A test message that passes sets the time again, once the
// password is saved again or its key is back. It changes nothing otherwise,
// and returns the storage's error.
//
// DESIGN: the mark is saved, not worked out at each read, since registration
// and amplop recover-admin read it without keys.
func (s *Service) MarkUntestedIfUnreadable(ctx context.Context) error {
	record, err := s.storage.ReadSystemEmail(ctx)
	if err != nil || record == nil || record.Password.IsZero() || record.TestedAt == nil {
		return err
	}
	if _, err := s.keys.Open(record.Password, passwordOwner(record.Server)); err == nil {
		return nil
	}
	if err := s.storage.UpdateSystemEmailTestedAt(ctx, record.Revision, nil); err != nil {
		return err
	}
	s.logger.WarnContext(ctx, "system email is marked as untested, since its saved password cannot be opened; save the password again and send a test message")
	return nil
}

// Save replaces the settings, records actorID as the administrator who saved
// them, clears their tested time, and returns them. Every successful save is
// audited, even one that changes nothing, and one over saved settings also
// emails the administrators, from a job it saves ([Service.SendChangeNotice]),
// and is shown to them in the app for [ChangeShownLifetime].
// It returns [emailaddress.ErrInvalid] for an invalid From address, and
// [ErrSessionEnded] when the session with sessionID, which the request was
// checked with, has ended.
func (s *Service) Save(ctx context.Context, actorID memberid.ID, sessionID uuid.UUID, input Input) (Settings, error) {
	from, err := emailaddress.Parse(input.FromAddress)
	if err != nil {
		return Settings{}, err
	}
	input.FromAddress = from
	if err := validateInput(input); err != nil {
		return Settings{}, err
	}

	// 1. Encrypt the password before the write lock is taken.
	var sealed encryption.Sealed
	if !input.Password.IsZero() {
		sealed = s.keys.Seal(input.Password, passwordOwner(input.Server))
	}

	// 2. Under the lock, decide which password to keep, and save.
	saved, err := s.storage.UpdateSystemEmail(ctx, actorID, sessionID, func(current *Record) (Change, error) {
		// Keeping the password for another server would let an administrator
		// send it there and read it, so a moved account needs it again.
		password := sealed
		if password.IsZero() && input.Username != "" && current != nil &&
			current.Host == input.Host && current.Port == input.Port && current.Username == input.Username {
			password = current.Password
		}
		if input.Username != "" && password.IsZero() {
			return Change{}, ErrPasswordRequired
		}
		record := Record{
			Server:      input.Server,
			Password:    password,
			FromAddress: input.FromAddress,
			FromName:    input.FromName,
		}
		return Change{Record: record, At: s.now()}, nil
	})
	if err != nil {
		return Settings{}, err
	}
	return settingsOf(saved, s.now()), nil
}

// passwordOwner returns the owner that binds the encrypted password to system
// email and to server's host, port, and username.
//
// NOTE: A ciphertext copied into other settings fails to decrypt. Changing the
// format makes every stored password unreadable.
func passwordOwner(server Server) string {
	// Quoting keeps the parts apart even when they contain the separator.
	return "system-email:" + strconv.Quote(server.Host) + ":" + strconv.Itoa(server.Port) + ":" + strconv.Quote(server.Username)
}

// validateInput applies the rules that need no saved state.
func validateInput(input Input) error {
	// TCP ports are 16 bits, and port 0 is reserved (RFC 6335).
	if input.Port < 1 || input.Port > 65535 {
		return errPort
	}
	switch input.Security {
	case SecurityTLS, SecuritySTARTTLS:
	case SecurityNone:
		// amplop never signs in without TLS, so the password never crosses the
		// network in clear text.
		if input.Username != "" {
			return ErrCleartextUsername
		}
	default:
		return errSecurity
	}
	// A host is a name of letters, digits, hyphens, and dots (RFC 1123) or an
	// IP address; neither holds a control character.
	if strings.ContainsFunc(input.Host, unicode.IsControl) {
		return ErrInvalidHost
	}
	// amplop's choice, following SASLprep, which forbids control characters
	// (RFC 4013) and which SASL PLAIN recommends but does not require (RFC 4616).
	if strings.ContainsFunc(input.Username, unicode.IsControl) {
		return ErrInvalidUsername
	}
	// The username's rule, and SASL PLAIN separates its fields with NUL and
	// guarantees only 255 octets (RFC 4616).
	password := input.Password.Reveal()
	if strings.ContainsFunc(password, unicode.IsControl) || len(password) > maxPasswordBytes {
		return ErrInvalidPassword
	}
	// amplop's choice, stricter than RFC 5322, which allows tabs and folded
	// lines in a display name.
	if strings.ContainsFunc(input.FromName, unicode.IsControl) {
		return ErrInvalidFromName
	}
	// amplop sends a password only with a username, so one alone is a mistake.
	if input.Username == "" && !input.Password.IsZero() {
		return ErrPasswordWithoutUsername
	}
	return nil
}

// ChangeShownLifetime is how long every administrator is told that a save
// replaced the settings. amplop's own choice: it covers a week away.
const ChangeShownLifetime = 7 * 24 * time.Hour

// changeShownUntil returns until when administrators are told that record
// replaced earlier settings, nil when it replaced none or that time has come.
func changeShownUntil(record Record, now time.Time) *time.Time {
	until := record.SavedAt.Add(ChangeShownLifetime)
	// A save with no settings in place has revision 1, and each later one adds
	// one.
	if record.Revision == 1 || !now.Before(until) {
		return nil
	}
	return &until
}

// settingsOf returns record as shown to administrators at now.
func settingsOf(record Record, now time.Time) Settings {
	return Settings{
		Server:           record.Server,
		HasPassword:      !record.Password.IsZero(),
		FromAddress:      record.FromAddress,
		FromName:         record.FromName,
		TestedAt:         record.TestedAt,
		SavedAt:          record.SavedAt,
		SavedByEmail:     record.SavedByEmail,
		ChangeShownUntil: changeShownUntil(record, now),
	}
}
