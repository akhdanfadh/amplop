// Package memberid holds a member's ID.
package memberid

import (
	"errors"
	"fmt"
	"log/slog"
)

// errEncode is what JSON gets in place of an [ID].
var errEncode = errors.New("memberid: an ID is not encoded; pass what Int64 returns where the number belongs")

// ID is a member's ID. The zero ID is no member's: the database numbers
// members from 1.
//
// DESIGN: the value is unexported, so the compiler refuses another number
// where an ID is asked, e.g. a connected account's ID, even converted.
// [From] makes one from a number, and a lint rule limits who calls it.
//
// DESIGN: ID has no String method on purpose: a package that takes a
// [fmt.Stringer] for a value, as pgx does for a query argument, would then
// take an ID as text. [ID.Format] has fmt print the number instead, so an
// ID reads as its number wherever a person reads it, as [ID.LogValue] does
// in a log line.
//
// NOTE: ID never implements encoding.TextUnmarshaler. Huma v2.41.0
// describes such a type as a string in the contract, which its docs do not
// say, so a body field of this type would change its schema.
type ID struct{ value int64 }

// From returns the ID whose value is value, e.g. one read from storage.
func From(value int64) ID { return ID{value: value} }

// Int64 returns the ID's value, e.g. for storage.
func (id ID) Int64() int64 { return id.value }

// IsZero reports whether id is the zero ID, which is no member's.
func (id ID) IsZero() bool { return id.value == 0 }

// Format writes the ID's value as a number with the caller's verb and
// flags, e.g. 42 for %d and %v, or 2a for %x. It implements
// [fmt.Formatter].
func (id ID) Format(f fmt.State, verb rune) {
	_, _ = fmt.Fprintf(f, fmt.FormatString(f, verb), id.value)
}

// LogValue returns the ID's value as a number, so a logged ID reads as
// one, e.g. "user_id":42. It implements [slog.LogValuer].
func (id ID) LogValue() slog.Value { return slog.Int64Value(id.value) }

// MarshalJSON returns an error, so JSON refuses an ID, alone or inside a
// value. It implements json.Marshaler.
func (id ID) MarshalJSON() ([]byte, error) {
	// JSON skips the unexported value and would write {}, losing the ID
	// silently, e.g. from a saved job input or step result or a response
	// body.
	return nil, errEncode
}
