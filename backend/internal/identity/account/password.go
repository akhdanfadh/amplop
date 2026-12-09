package account

import (
	"errors"
	"unicode/utf8"

	"amplop/internal/util/sensitive"
)

// Password bounds count Unicode code points, matching HTTP setup validation.
const (
	PasswordMinLength = 15
	PasswordMaxLength = 128
)

// ErrPasswordInvalid means a password breaks the length rule.
var ErrPasswordInvalid = errors.New("password must contain 15 to 128 characters")

// ValidatePassword returns [ErrPasswordInvalid] unless password is valid UTF-8
// of [PasswordMinLength] to [PasswordMaxLength] characters, and nil otherwise.
func ValidatePassword(password sensitive.Text) error {
	// The rule counts characters, so it reads the text itself.
	text := password.Reveal()
	length := utf8.RuneCountInString(text)
	if !utf8.ValidString(text) || length < PasswordMinLength || length > PasswordMaxLength {
		return ErrPasswordInvalid
	}
	return nil
}
