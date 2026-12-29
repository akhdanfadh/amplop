package encryption

import (
	"fmt"
	"slices"
	"strings"
)

// StoredSecret is a [Sealed] with what a check of the keys needs to open and
// name it.
type StoredSecret struct {
	Kind   string // what it is, as an operator reads it, in the plural, e.g. "connected account tokens"
	Owner  string // what [Keyring.Seal] bound it to
	Sealed Sealed
}

// KeyCheck is what [Keyring.Check] found for the secrets stored under one
// key ID.
type KeyCheck struct {
	KeyID        string
	ListPosition int // the key's position in the list, from 1; 0 if the list does not have the key
	Opened       KindCounts
	Unopened     KindCounts
}

// KindCounts is a number of secrets for each kind, in the order the kinds
// were first counted.
type KindCounts []kindCount

type kindCount struct {
	kind  string
	count int
}

// Check opens every one of stored and returns what it found: for each key of
// the list, in its order, then for each other key ID, in the order they
// first appear. It keeps no opened secret.
func (r *Keyring) Check(stored []StoredSecret) []KeyCheck {
	checks := make([]KeyCheck, len(r.ids))
	for i, id := range r.ids {
		checks[i] = KeyCheck{KeyID: id, ListPosition: i + 1}
	}
	for _, secret := range stored {
		id := secret.Sealed.KeyID()
		i := slices.IndexFunc(checks, func(c KeyCheck) bool { return c.KeyID == id })
		if i < 0 {
			i = len(checks)
			checks = append(checks, KeyCheck{KeyID: id})
		}
		if _, err := r.Open(secret.Sealed, secret.Owner); err != nil {
			checks[i].Unopened.add(secret.Kind)
			continue
		}
		checks[i].Opened.add(secret.Kind)
	}
	return checks
}

// add counts one more secret of kind.
func (c *KindCounts) add(kind string) {
	i := slices.IndexFunc(*c, func(k kindCount) bool { return k.kind == kind })
	if i < 0 {
		i = len(*c)
		*c = append(*c, kindCount{kind: kind})
	}
	(*c)[i].count++
}

// String returns each kind with its number, e.g. "authenticator secrets:
// 5, system email password: 1", or "none".
func (c KindCounts) String() string {
	if len(c) == 0 {
		return "none"
	}
	parts := make([]string, len(c))
	for i, k := range c {
		parts[i] = fmt.Sprintf("%s: %d", k.kind, k.count)
	}
	return strings.Join(parts, ", ")
}
