// Package sensitive holds text that must not be printed, logged, or saved
// by accident: a password, a session or link secret, an API key, a token.
//
// DESIGN: a [Text] goes in through [NewText] and comes out only through
// [Text.Reveal], so searching for Reveal lists every place that reads one.
// What is written for a person, fmt's verbs and a log line, shows a fixed
// placeholder. What is written for a program, JSON, XML, gob, a query
// argument, is refused with an error: a placeholder saved there would
// later be read back as the text itself, e.g. as a password.
//
// Three things show the text all the same, and no type can stop them:
// code that prints what Reveal returned, or sends it to a server that
// quotes it in its reply; a printer that follows pointers into unexported
// fields, as the diff of a failed testify assertion and a debugger do; and
// the process's memory, which is not wiped.
package sensitive

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
)

// placeholder is what a [Text] prints as, whatever it holds.
const placeholder = "[redacted]"

// errEncode is what an encoder gets in place of a [Text].
var errEncode = errors.New("sensitive: a Text is not encoded; pass what Reveal returns where the text itself belongs")

// Text is text that prints as a placeholder with every fmt verb and in a
// log line, and that JSON, XML, and gob refuse to encode. The zero Text
// holds no text.
//
// DESIGN: the text sits behind a pointer. fmt calls no method on a value
// it cannot read as an interface, i.e. one in an unexported field, and
// none for %p and %w, and prints the fields instead; of a pointer it
// prints the address. A string field, or a named string type, would print
// the text there.
//
// Text has no String method on purpose: a package that takes a
// [fmt.Stringer] for a value, as pgx does for a query argument, would save
// the placeholder as if it were the text.
type Text struct {
	// Two Texts made from the same text have different pointers, so ==
	// would call them different. This makes == a compile error.
	_     [0]func()
	value *string
}

// NewText returns value as a [Text]. An empty value gives the zero Text.
func NewText(value string) Text {
	if value == "" {
		return Text{}
	}
	return Text{value: &value}
}

// Reveal returns the text itself, empty for the zero Text. Call it where
// the text is used, e.g. hashed, compared, or sent, not earlier.
func (t Text) Reveal() string {
	if t.value == nil {
		return ""
	}
	return *t.value
}

// IsZero reports whether t holds no text.
func (t Text) IsZero() bool {
	return t.value == nil
}

// Format writes the placeholder for every verb and flag, so no fmt verb
// prints the text. It implements [fmt.Formatter].
func (t Text) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, placeholder)
}

// LogValue returns the placeholder, so a Text logged as an attribute reads
// the same with every handler. It implements [slog.LogValuer].
func (t Text) LogValue() slog.Value {
	return slog.StringValue(placeholder)
}

// MarshalText returns an error, so JSON and every other encoder that asks
// for text refuses a Text, alone or inside a value. It implements
// [encoding.TextMarshaler].
func (t Text) MarshalText() ([]byte, error) {
	return nil, errEncode
}
