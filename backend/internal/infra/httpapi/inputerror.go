package httpapi

import (
	"fmt"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// publicInputError builds safe correction text and precise required-field paths.
// Unrecognized Huma messages stay generic because they can contain input values.
func publicInputError(api huma.API, ctx huma.Context, detail *huma.ErrorDetail) InputError {
	out := InputError{Location: detail.Location, Message: "Enter a valid value."}
	if message, found := safeMessage(detail.Message); found {
		out.Message = message
		if combined := rangeCorrection(inputSchema(api, ctx.Operation(), detail.Location)); combined != "" {
			out.Message = combined
		}
		return out
	}

	// Every other failure of an address field, e.g. a malformed address or
	// a number in its place, reads as InvalidEmail's does.
	if schema := inputSchema(api, ctx.Operation(), detail.Location); schema != nil && schema.Format == emailFormat {
		out.Message = invalidEmailMessage
		return out
	}

	field, required := strings.CutPrefix(detail.Message, requiredFieldPrefix)
	if !required || field == "" {
		return out
	}

	out.Location += "." + field
	out.Message = "This field is required."
	return out
}

// safeMessage returns amplop's safe text in a Huma message, and whether
// it has any.
func safeMessage(raw string) (string, bool) {
	if message, marked := strings.CutPrefix(raw, safeMessagePrefix); marked {
		return message, true
	}
	message, fixed := fixedInputMessages[raw]
	return message, fixed
}

// rangeCorrection combines simple field limits without replacing other rules.
// More restrictive numeric rules keep their original correction messages.
func rangeCorrection(schema *huma.Schema) string {
	if schema == nil || len(schema.Enum) > 0 || schema.Const != nil {
		return ""
	}

	switch schema.Type {
	case huma.TypeInteger, huma.TypeNumber:
		if schema.Minimum == nil || schema.Maximum == nil {
			return ""
		}
		if schema.MultipleOf != nil || schema.ExclusiveMinimum != nil || schema.ExclusiveMaximum != nil {
			return ""
		}
		kind := "a number"
		if schema.Type == huma.TypeInteger {
			kind = "a whole number"
		}
		return fmt.Sprintf("Enter %s from %v to %v.", kind, *schema.Minimum, *schema.Maximum)
	case huma.TypeString:
		if schema.MinLength == nil || schema.MaxLength == nil {
			return ""
		}
		return fmt.Sprintf("Use %d to %d characters.", *schema.MinLength, *schema.MaxLength)
	default:
		return ""
	}
}
