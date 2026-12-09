// Package systememail owns the instance's own mail sender: its settings, test
// messages, and the [Mailer] that sends amplop's messages with them. It is
// separate from the mailboxes members connect.
package systememail

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"

	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// Security selects how the connection to the mail server is protected.
type Security string

// The ways to protect the connection.
const (
	SecurityTLS      Security = "tls"      // TLS from the first byte, usually port 465.
	SecuritySTARTTLS Security = "starttls" // Required upgrade of a plain connection, usually port 587.
	SecurityNone     Security = "none"     // No protection: local development, never with credentials.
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
	TestedAt    *time.Time // nil: the current settings have not passed a test
}

// Password is an encrypted password and the ID of the key that sealed it.
type Password struct {
	KeyID      string
	Ciphertext []byte
}

// Record is the saved configuration. Username is empty, and Password nil,
// when the server needs no sign-in. [Storage] sets TestedAt and Revision: a
// save clears TestedAt and adds one to Revision, ignoring the Record's values.
type Record struct {
	Server
	Password    *Password
	FromAddress string
	FromName    string
	TestedAt    *time.Time
	Revision    int64
}

// Change is what [Storage.UpdateSystemEmail] saves: the record, and when
// the administrator saved it, which the audit event records.
type Change struct {
	Record Record
	At     time.Time
}

// Storage keeps the one configuration row.
type Storage interface {
	// ReadSystemEmail returns the saved record, nil when none is saved.
	ReadSystemEmail(ctx context.Context) (*Record, error)

	// UpdateSystemEmail serializes writers, loads the record (nil if absent),
	// calls update, saves the record it returns, and records that actorID
	// saved the settings at its time, all in one transaction. The event holds
	// no setting values.
	// An error from update rolls back and is returned unchanged.
	UpdateSystemEmail(ctx context.Context, actorID memberid.ID, update func(*Record) (Change, error)) error
}

type sealer interface {
	Seal(plaintext sensitive.Text, owner string) (string, []byte, error)
}

// Service reads and saves the settings.
type Service struct {
	storage    Storage
	encryption sealer
	now        func() time.Time
}

// NewService supplies storage, the keys that encrypt the password, and the
// clock that dates saves.
func NewService(storage Storage, encryption sealer, now func() time.Time) *Service {
	return &Service{storage: storage, encryption: encryption, now: now}
}

// Settings returns the saved settings, nil when none are saved.
func (s *Service) Settings(ctx context.Context) (*Settings, error) {
	record, err := s.storage.ReadSystemEmail(ctx)
	if err != nil || record == nil {
		return nil, err
	}
	settings := settingsOf(*record)
	return &settings, nil
}

// Save replaces the settings, records actorID as the administrator who saved
// them, clears their tested time, and returns them. Every successful save is
// audited, even one that changes nothing. It returns
// [emailaddress.ErrInvalid] for an invalid From address.
func (s *Service) Save(ctx context.Context, actorID memberid.ID, input Input) (Settings, error) {
	// 1. Refuse invalid input before any work.
	from, err := emailaddress.Parse(input.FromAddress)
	if err != nil {
		return Settings{}, err
	}
	input.FromAddress = from
	if err := validateInput(input); err != nil {
		return Settings{}, err
	}

	// 2. Encrypt the password before the write lock is taken.
	var sealed *Password
	if !input.Password.IsZero() {
		keyID, ciphertext, err := s.encryption.Seal(input.Password, passwordOwner(input.Server))
		if err != nil {
			return Settings{}, err
		}
		sealed = &Password{KeyID: keyID, Ciphertext: ciphertext}
	}

	// 3. Under the lock, decide which password to keep, and save.
	var saved Record
	err = s.storage.UpdateSystemEmail(ctx, actorID, func(current *Record) (Change, error) {
		// Keeping the password for another server would let an administrator
		// send it there and read it, so a moved account needs it again.
		password := sealed
		if password == nil && input.Username != "" && current != nil &&
			current.Host == input.Host && current.Port == input.Port && current.Username == input.Username {
			password = current.Password
		}
		if input.Username != "" && password == nil {
			return Change{}, ErrPasswordRequired
		}
		saved = Record{
			Server:      input.Server,
			Password:    password,
			FromAddress: input.FromAddress,
			FromName:    input.FromName,
		}
		return Change{Record: saved, At: s.now().UTC()}, nil
	})
	if err != nil {
		return Settings{}, err
	}
	return settingsOf(saved), nil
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

func settingsOf(record Record) Settings {
	return Settings{
		Server:      record.Server,
		HasPassword: record.Password != nil,
		FromAddress: record.FromAddress,
		FromName:    record.FromName,
		TestedAt:    record.TestedAt,
	}
}
