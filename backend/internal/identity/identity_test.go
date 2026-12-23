package identity

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// [New] gives the services that send only from jobs, password reset's and
// the recovery notice's, a sender with backgroundSendTimeout. The compiler
// cannot hold this: that sender and a request's have one type, and with a
// request's a slow server would cut a job's send off, and the job would mail
// it again.
func TestNewGivesJobsBackgroundSendTimeout(t *testing.T) {
	// Given a sender that ends each send within a request's time.
	sender := smtp.NewSender("", microtime.Now)

	// When the area is built with it.
	area := New(nil, nil, nil, nil, sensitive.Text{}, sender, microtime.Now, slog.New(slog.DiscardHandler))

	// Then each job's service sends with the jobs' timeout.
	for _, c := range []struct {
		name      string
		service   any
		mailField string // the field that holds its system email service
	}{
		{"password reset", area.jobs.PasswordReset, "mail"},
		{"recovery notice", area.jobs.RecoveryNotices, "mailer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			timeout := fieldAt(t, c.service, c.mailField, "sender", "timeout")
			assert.Equal(t, backgroundSendTimeout, time.Duration(timeout.Int()))
		})
	}
}

// fieldAt returns the field that path, a list of field names, leads to from
// value, a struct, through the pointers and interfaces on the way. It fails
// the test, naming the field, when one on the path is missing.
func fieldAt(t *testing.T, value any, path ...string) reflect.Value {
	t.Helper()
	at := reflect.ValueOf(value)
	for i, name := range path {
		for at.Kind() == reflect.Pointer || at.Kind() == reflect.Interface {
			at = at.Elem()
		}
		read := strings.Join(path[:i+1], ".")
		require.Equal(t, reflect.Struct, at.Kind(), "no struct to read %s of %T from", read, value)
		at = at.FieldByName(name)
		require.True(t, at.IsValid(), "%T has no field %s", value, read)
	}
	return at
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
