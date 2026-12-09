package identity

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// [New] sets every field of the services each role mounts, so no
// operation answers 500 and no job is left out for a service someone
// forgot to build. The compiler cannot hold this: a field missing from a
// struct literal compiles.
func TestNewBuildsEveryFeature(t *testing.T) {
	// A sender that never connects: New derives the jobs' sender from it.
	sender := smtp.NewSender("", microtime.Now)
	area := New(nil, nil, nil, nil, sensitive.Text{}, sender, microtime.Now, slog.New(slog.DiscardHandler))

	for name, state := range fieldStates(area.api) {
		assert.Equal(t, fieldSet, state, "identityapi.Services.%s", name)
	}
	for name, state := range fieldStates(area.jobs) {
		assert.Equal(t, fieldSet, state, "identityjobs.Services.%s", name)
	}
}

// fieldState is what one field of a Services struct holds.
type fieldState string

const (
	fieldSet fieldState = "set"
	fieldNil fieldState = "nil"
	// fieldNilPointer is an interface holding a nil pointer, which passes a
	// nil check.
	fieldNilPointer fieldState = "nil pointer"
)

// fieldStates returns the state of each field of services, a struct, by
// field name. A zero field of any kind counts as nil.
func fieldStates(services any) map[string]fieldState {
	value := reflect.ValueOf(services)
	states := map[string]fieldState{}
	for i := range value.NumField() {
		field := value.Field(i)
		name := value.Type().Field(i).Name
		switch {
		case field.IsZero():
			states[name] = fieldNil
		case field.Kind() == reflect.Interface && field.Elem().Kind() == reflect.Pointer && field.Elem().IsNil():
			states[name] = fieldNilPointer
		default:
			states[name] = fieldSet
		}
	}
	return states
}
