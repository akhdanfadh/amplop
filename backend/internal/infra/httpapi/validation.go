package httpapi

import (
	"fmt"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"
)

const requiredFieldPrefix = "amplop-internal-required:"

// safeMessagePrefix marks a message as amplop's own safe text, written
// from public schema limits, never from submitted values.
//
// DESIGN: Huma's error detail names no rule, only a message. The rule and
// its limit exist as values only when Huma formats a message, so the
// formatter words amplop's text there and marks it, instead of keeping a
// lookup from Huma's wording that every API built in the process shares.
const safeMessagePrefix = "amplop-internal-safe:"

// SafeMessage marks text, amplop's own words, as safe to send as an
// input's message in a 422 that a resolver's errors become.
func SafeMessage(text string) string {
	return safeMessagePrefix + text
}

// fixedInputMessages words the Huma messages that Huma adds as they are,
// without formatting them, so the formatter never marks them.
var fixedInputMessages = map[string]string{
	validation.MsgExpectedInteger: "Enter a whole number.",
}

// emailFormat is the contract's format for an email address field (JSON
// Schema's "idn-email", RFC 6531 addresses).
const emailFormat = "idn-email"

// configureValidation makes Huma's messages carry amplop's safe text for
// rules it can word, before Huma caches its messages. Required fields also
// carry a private marker for the missing field name.
func configureValidation() {
	original := huma.ErrorFormatter
	huma.ErrorFormatter = func(format string, args ...any) string {
		if len(args) != 1 {
			return original(format, args...)
		}

		if format == validation.MsgExpectedRequiredProperty {
			field, ok := args[0].(string)
			if !ok {
				return original(format, args...)
			}
			return requiredFieldPrefix + field
		}

		if message := inputCorrection(format, args[0]); message != "" {
			return safeMessagePrefix + message
		}
		return original(format, args...)
	}
}

// inputCorrection formats only known rules whose arguments are public limits.
// Unknown templates and argument types keep the generic fallback.
func inputCorrection(format string, value any) string {
	switch format {
	case validation.MsgExpectedMinimumNumber, validation.MsgExpectedMaximumNumber:
		limit, ok := value.(float64)
		if !ok {
			return ""
		}
		if format == validation.MsgExpectedMinimumNumber {
			return fmt.Sprintf("Enter %v or more.", limit)
		}
		return fmt.Sprintf("Enter %v or less.", limit)
	case validation.MsgExpectedMinLength, validation.MsgExpectedMaxLength:
		limit, ok := value.(int)
		if !ok {
			return ""
		}
		unit := "characters"
		if limit == 1 {
			unit = "character"
		}
		if format == validation.MsgExpectedMinLength {
			return fmt.Sprintf("Use at least %d %s.", limit, unit)
		}
		return fmt.Sprintf("Use at most %d %s.", limit, unit)
	case validation.MsgExpectedMaxItems:
		limit, ok := value.(int)
		if !ok {
			return ""
		}
		return MaxItemsMessage(limit)
	default:
		return ""
	}
}

// MaxItemsMessage returns the correction for a list longer than limit.
func MaxItemsMessage(limit int) string {
	if limit == 1 {
		return "Use at most 1 item."
	}
	return fmt.Sprintf("Use at most %d items.", limit)
}
