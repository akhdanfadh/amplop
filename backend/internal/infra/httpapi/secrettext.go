package httpapi

import (
	"encoding/json"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/util/sensitive"
)

// SecretText is a secret in a request body, e.g. a password: a JSON string
// held as a [sensitive.Text]. It prints, logs and encodes as the Text does,
// and its schema is a string's, so the field's tags, e.g. writeOnly and
// maxLength, describe it as they describe a string field.
type SecretText struct {
	// NOTE: embedded, so fmt, slog and encoders use the Text's methods; in
	// an unexported field they would skip them, and JSON would write {}.
	sensitive.Text
}

// UnmarshalJSON reads a JSON string into the Text. It leaves the Text as
// it is for null, and returns an error for any other JSON value.
func (s *SecretText) UnmarshalJSON(data []byte) error {
	var value *string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	// encoding/json leaves a string as it is for null, and the schema lets
	// null through for a field that is not required, e.g. a password left
	// out to keep the saved one.
	if value == nil {
		return nil
	}
	s.Text = sensitive.NewText(*value)
	return nil
}

// Schema returns the schema of a string. It implements
// [huma.SchemaProvider].
func (SecretText) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[string](), true, "")
}
