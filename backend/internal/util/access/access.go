// Package access names how much access an operation asks of its caller.
package access

// Level is how much access an operation asks of its caller, or how much a
// session gives. The zero Level is no level: nothing may be called at it.
type Level int

// The levels, from the least to the most. The zero value is left out, so
// a level forgotten in a struct is no level, never Public.
const (
	// Public is anyone, with a session or without.
	Public Level = iota + 1
	// Session is any live session, also one that maintenance keeps out.
	Session
	// Member is a session that may do what a member does.
	Member
	// Admin is an administrator's session.
	Admin
)
