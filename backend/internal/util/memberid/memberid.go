// Package memberid holds a member's ID.
package memberid

// ID is a member's ID. The zero ID is no member's: the database numbers
// members from 1.
//
// DESIGN: the value is unexported, so the compiler refuses another number
// where an ID is asked, e.g. a connected account's ID, even converted.
// [From] makes one from a number, and a lint rule limits who calls it.
//
// NOTE: ID never implements encoding.TextUnmarshaler. Huma v2.39.1
// describes such a type as a string in the contract, which its docs do not
// say, so a body field of this type would change its schema.
type ID struct{ value int64 }

// From returns the ID whose value is value, e.g. one read from storage.
func From(value int64) ID { return ID{value: value} }

// Int64 returns the ID's value, e.g. for storage.
func (id ID) Int64() int64 { return id.value }
