package mail

import (
	"log/slog"
	"net/url"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/messagecontent/s3"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/microtime"
)

// gmailFields names the services that call Gmail, which [New] builds only
// with a Google client that has credentials. Each struct has its own: both
// have an OutgoingMessages, and only the jobs' one calls Gmail.
var gmailFields = map[string]bool{
	"mailapi.Services.ConversationActions": true,
	"mailapi.Services.Labels":              true,
	"mailjobs.Services.OutgoingMessages":   true,
	"mailjobs.Services.FullSyncs":          true,
	"mailjobs.Services.Polls":              true,
	"mailjobs.Services.SyncSchedule":       true,
	"mailjobs.Services.MessageBodies":      true,
}

// [New] sets every field of the services each role mounts, so no
// operation answers 500 and no job is left out for a service someone
// forgot to build. With a Google client that has no credentials it leaves
// Gmail's fields nil interfaces, which the operations and jobs read as
// "Gmail is not set up". The compiler cannot hold this: a field missing
// from a struct literal or from [addGmail] compiles.
func TestNewBuildsEveryFeature(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	// Real connectors, built without asking anything: a nil store would sit
	// in a field as a nil pointer.
	content := s3.New(s3.Settings{Endpoint: &url.URL{Scheme: "http", Host: "localhost"}})
	index := meilisearch.New("http://localhost", "", "")
	// Made-up credentials: building the client calls no one.
	gmail := google.New(google.Settings{ClientID: "test-client", ClientSecret: "test-secret"}, microtime.Now)
	noGmail := google.New(google.Settings{}, microtime.Now)

	withGmail := New(nil, nil, nil, gmail, content, index, microtime.Now, logger)
	withoutGmail := New(nil, nil, nil, noGmail, content, index, microtime.Now, logger)

	// What the Gmail build sets, to tell an unlisted Gmail service from a
	// missing one.
	setWithGmail := map[string]bool{}
	for name, state := range fieldStates(withGmail.api) {
		setWithGmail["mailapi.Services."+name] = state == fieldSet
	}
	for name, state := range fieldStates(withGmail.jobs) {
		setWithGmail["mailjobs.Services."+name] = state == fieldSet
	}

	gmailSeen := map[string]bool{}
	for _, built := range []struct {
		name     string
		gmail    bool
		services any
	}{
		{"mailapi.Services", true, withGmail.api},
		{"mailjobs.Services", true, withGmail.jobs},
		{"mailapi.Services", false, withoutGmail.api},
		{"mailjobs.Services", false, withoutGmail.jobs},
	} {
		for name, state := range fieldStates(built.services) {
			field := built.name + "." + name
			want := fieldSet
			if gmailFields[field] && !built.gmail {
				want = fieldNil
				gmailSeen[field] = true
			}
			hint := ""
			if want == fieldSet && state == fieldNil && setWithGmail[field] {
				hint = " (a service that calls Gmail belongs in gmailFields)"
			}
			assert.Equal(t, want, state, "gmail=%t %s%s", built.gmail, field, hint)
		}
	}
	// A name in gmailFields that no field has would hold nothing.
	assert.Len(t, gmailSeen, len(gmailFields))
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
