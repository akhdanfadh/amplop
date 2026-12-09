package systememail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

type memoryStorage struct {
	record *Record
	actors []memberid.ID // one per committed save
	times  []time.Time   // one per committed save
	err    error
}

func (m *memoryStorage) ReadSystemEmail(context.Context) (*Record, error) {
	return m.record, m.err
}

func (m *memoryStorage) UpdateSystemEmail(_ context.Context, actorID memberid.ID, update func(*Record) (Change, error)) error {
	if m.err != nil {
		return m.err
	}
	change, err := update(m.record)
	if err != nil {
		return err
	}
	// Like the table: a save clears the tested time and is a new revision.
	next := change.Record
	m.times = append(m.times, change.At)
	next.TestedAt, next.Revision = nil, 1
	if m.record != nil {
		next.Revision = m.record.Revision + 1
	}
	m.record = &next
	m.actors = append(m.actors, actorID)
	return nil
}

func (m *memoryStorage) UpdateSystemEmailTestedAt(_ context.Context, revision int64, testedAt *time.Time) error {
	if m.err != nil {
		return m.err
	}
	if m.record == nil || m.record.Revision != revision {
		return nil
	}
	next := *m.record
	next.TestedAt = testedAt
	m.record = &next
	return nil
}

// adminID is the administrator saving settings in these tests.
var adminID = memberid.From(7)

// signInOwner is the password owner for [inputWithSignIn]'s server and account.
const signInOwner = `system-email:"smtp.example.com":587:"amplop@example.com"`

// fakeKeyring seals by prefixing "sealed:" and opens only for the sealing owner.
type fakeKeyring struct {
	owner     string
	plaintext []byte
	err       error
}

func (f *fakeKeyring) Seal(plaintext sensitive.Text, owner string) (string, []byte, error) {
	f.owner, f.plaintext = owner, []byte(plaintext.Reveal())
	return "1", []byte("sealed:" + owner + ":" + plaintext.Reveal()), f.err
}

func (f *fakeKeyring) Open(id string, ciphertext []byte, owner string) (sensitive.Text, error) {
	plaintext, ok := strings.CutPrefix(string(ciphertext), "sealed:"+owner+":")
	if f.err != nil || id != "1" || !ok {
		return sensitive.Text{}, errors.Join(f.err, errors.New("cannot open"))
	}
	return sensitive.NewText(plaintext), nil
}

// inputWithSignIn is a typical provider's settings with a username and password.
func inputWithSignIn() Input {
	return Input{
		Server: Server{
			Host:     "smtp.example.com",
			Port:     587,
			Security: SecuritySTARTTLS,
			Username: "amplop@example.com",
		},
		Password:    sensitive.NewText("app password"),
		FromAddress: "amplop@example.com",
		FromName:    "amplop",
	}
}

// storedSignIn is what saving [inputWithSignIn] stores, tested at a fixed time.
func storedSignIn() *Record {
	tested := time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)
	return &Record{
		Server:      Server{Host: "smtp.example.com", Port: 587, Security: SecuritySTARTTLS, Username: "amplop@example.com"},
		Password:    &Password{KeyID: "1", Ciphertext: []byte("stored")},
		FromAddress: "amplop@example.com", FromName: "amplop", TestedAt: &tested, Revision: 3,
	}
}

func TestSystemEmailNotConfigured(t *testing.T) {
	service := NewService(&memoryStorage{}, &fakeKeyring{}, func() time.Time { return testNow })

	settings, err := service.Settings(t.Context())
	require.NoError(t, err)

	assert.Nil(t, settings)
}

func TestSystemEmailSave(t *testing.T) {
	storage, sealer := &memoryStorage{}, &fakeKeyring{}
	service := NewService(storage, sealer, func() time.Time { return testNow })

	saved, err := service.Save(t.Context(), adminID, inputWithSignIn())
	require.NoError(t, err)

	assert.Equal(t, Settings{
		Server:      Server{Host: "smtp.example.com", Port: 587, Security: SecuritySTARTTLS, Username: "amplop@example.com"},
		HasPassword: true,
		FromAddress: "amplop@example.com", FromName: "amplop",
	}, saved)
	assert.Equal(t, signInOwner, sealer.owner)
	assert.Equal(t, []byte("app password"), sealer.plaintext)
	require.NotNil(t, storage.record)
	assert.Equal(t, &Password{KeyID: "1", Ciphertext: []byte("sealed:" + signInOwner + ":app password")}, storage.record.Password)
	assert.Equal(t, []memberid.ID{adminID}, storage.actors, "the save names its administrator")
	assert.Equal(t, []time.Time{testNow}, storage.times, "the save is dated by the clock")
	read, err := service.Settings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, &saved, read)
}

// The From address is saved as [emailaddress.Parse] returns it.
func TestSystemEmailSaveFromAddress(t *testing.T) {
	input := inputWithSignIn()
	input.FromAddress = " \tAmplop@Example.COM\t"
	storage := &memoryStorage{}

	saved, err := NewService(storage, &fakeKeyring{}, func() time.Time { return testNow }).Save(t.Context(), adminID, input)
	require.NoError(t, err)

	assert.Equal(t, "amplop@example.com", saved.FromAddress)
	require.NotNil(t, storage.record)
	assert.Equal(t, "amplop@example.com", storage.record.FromAddress)
}

// The owner keeps its parts apart, so moving text between them changes it,
// and its text stays as stored passwords were sealed for.
func TestSystemEmailPasswordOwner(t *testing.T) {
	// A changed text makes every stored password unreadable.
	assert.Equal(t, `system-email:"smtp.example.com":587:"amplop@example.com"`,
		passwordOwner(Server{Host: "smtp.example.com", Port: 587, Security: SecuritySTARTTLS, Username: "amplop@example.com"}))
	assert.NotEqual(t, passwordOwner(Server{Host: "a:1", Port: 2, Username: "b"}), passwordOwner(Server{Host: "a", Port: 1, Username: `2:"b`}))
	assert.NotEqual(t, passwordOwner(Server{Host: "smtp.example.com", Port: 587, Username: "a"}), passwordOwner(Server{Host: "smtp.example.com", Port: 465, Username: "a"}))
}

func TestSystemEmailSaveWithoutSignIn(t *testing.T) {
	for _, security := range []Security{SecurityTLS, SecuritySTARTTLS, SecurityNone} {
		t.Run(string(security), func(t *testing.T) {
			storage := &memoryStorage{record: storedSignIn()}
			input := Input{Server: Server{Host: "smtp.example.com", Port: 587, Security: security}, FromAddress: "amplop@example.com", FromName: "amplop"}

			saved, err := NewService(storage, &fakeKeyring{}, func() time.Time { return testNow }).Save(t.Context(), adminID, input)
			require.NoError(t, err)

			assert.False(t, saved.HasPassword)
			assert.Empty(t, saved.Username)
			require.NotNil(t, storage.record)
			assert.Empty(t, storage.record.Username)
			assert.Nil(t, storage.record.Password, "removing the username removes the password")
		})
	}
}

func TestSystemEmailSaveKeepsPassword(t *testing.T) {
	stored := storedSignIn()
	storage, sealer := &memoryStorage{record: stored}, &fakeKeyring{}
	input := inputWithSignIn()
	input.Password, input.Security, input.FromName = sensitive.Text{}, SecurityTLS, "Mail"

	saved, err := NewService(storage, sealer, func() time.Time { return testNow }).Save(t.Context(), adminID, input)
	require.NoError(t, err)

	assert.True(t, saved.HasPassword)
	assert.Nil(t, sealer.plaintext, "an empty password is not encrypted")
	require.NotNil(t, storage.record)
	assert.Same(t, stored.Password, storage.record.Password)
	assert.Equal(t, SecurityTLS, storage.record.Security)
}

func TestSystemEmailSaveReplacesPassword(t *testing.T) {
	storage := &memoryStorage{record: storedSignIn()}

	_, err := NewService(storage, &fakeKeyring{}, func() time.Time { return testNow }).Save(t.Context(), adminID, inputWithSignIn())
	require.NoError(t, err)

	require.NotNil(t, storage.record)
	assert.Equal(t, &Password{KeyID: "1", Ciphertext: []byte("sealed:" + signInOwner + ":app password")}, storage.record.Password)
}

func TestSystemEmailSaveClearsTested(t *testing.T) {
	storage := &memoryStorage{record: storedSignIn()}
	input := inputWithSignIn()
	input.Password = sensitive.Text{}

	saved, err := NewService(storage, &fakeKeyring{}, func() time.Time { return testNow }).Save(t.Context(), adminID, input)
	require.NoError(t, err)

	assert.Nil(t, saved.TestedAt)
	require.NotNil(t, storage.record)
	assert.Nil(t, storage.record.TestedAt, "even unchanged settings need a new test")
}

// A password of exactly 255 bytes fits SASL PLAIN, whatever its characters.
func TestSystemEmailSaveLongestPassword(t *testing.T) {
	storage, sealer := &memoryStorage{}, &fakeKeyring{}
	input := inputWithSignIn()
	input.Password = sensitive.NewText(strings.Repeat("é", 127) + "a") // 255 bytes

	_, err := NewService(storage, sealer, func() time.Time { return testNow }).Save(t.Context(), adminID, input)
	require.NoError(t, err)

	assert.Equal(t, []byte(input.Password.Reveal()), sealer.plaintext)
}

func TestSystemEmailSaveRejected(t *testing.T) {
	cleartext := inputWithSignIn()
	cleartext.Security = SecurityNone
	orphan := inputWithSignIn()
	orphan.Username = ""
	unknown := inputWithSignIn()
	unknown.Security = "ssl"
	port := inputWithSignIn()
	port.Port = 65536
	host := inputWithSignIn()
	host.Host = "smtp.example.com\r\nRCPT TO:<x@example.net>"
	username := inputWithSignIn()
	username.Username = "amplop\x00admin"
	nulPassword := inputWithSignIn()
	nulPassword.Password = sensitive.NewText("app\x00password")
	longPassword := inputWithSignIn()
	longPassword.Password = sensitive.NewText(strings.Repeat("é", 128)) // 128 characters, 256 bytes
	fromName := inputWithSignIn()
	fromName.FromName = "amplop\u0085"
	fromAddress := inputWithSignIn()
	fromAddress.FromAddress = "amplop <amplop@example.com>"
	for _, c := range []struct {
		name  string
		input Input
		want  error
	}{
		{"username without TLS", cleartext, ErrCleartextUsername},
		{"password without username", orphan, ErrPasswordWithoutUsername},
		{"unknown security", unknown, errSecurity},
		{"port out of range", port, errPort},
		{"control in host", host, ErrInvalidHost},
		{"control in username", username, ErrInvalidUsername},
		{"control in password", nulPassword, ErrInvalidPassword},
		{"password over 255 bytes", longPassword, ErrInvalidPassword},
		{"control in from name", fromName, ErrInvalidFromName},
		{"invalid from address", fromAddress, emailaddress.ErrInvalid},
	} {
		t.Run(c.name, func(t *testing.T) {
			stored := storedSignIn()
			storage, sealer := &memoryStorage{record: stored}, &fakeKeyring{}

			saved, err := NewService(storage, sealer, func() time.Time { return testNow }).Save(t.Context(), adminID, c.input)
			require.ErrorIs(t, err, c.want)

			assert.Empty(t, saved)
			assert.Same(t, stored, storage.record)
			assert.Empty(t, storage.actors, "a rejected save is not audited")
			assert.Nil(t, sealer.plaintext, "rejected settings are not encrypted")
		})
	}
}

// A username needs a password entered for this host, port, and username.
func TestSystemEmailSavePasswordRequired(t *testing.T) {
	withoutSignIn := storedSignIn()
	withoutSignIn.Username, withoutSignIn.Password = "", nil
	for _, c := range []struct {
		name   string
		stored *Record
		change func(*Input)
	}{
		{"first save", nil, func(*Input) {}},
		{"stored without password", withoutSignIn, func(*Input) {}},
		{"new host", storedSignIn(), func(in *Input) { in.Host = "smtp.attacker.example" }},
		{"new port", storedSignIn(), func(in *Input) { in.Port = 465 }},
		{"new username", storedSignIn(), func(in *Input) { in.Username = "other@example.com" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			storage := &memoryStorage{record: c.stored}
			input := inputWithSignIn()
			input.Password = sensitive.Text{}
			c.change(&input)

			saved, err := NewService(storage, &fakeKeyring{}, func() time.Time { return testNow }).Save(t.Context(), adminID, input)
			require.ErrorIs(t, err, ErrPasswordRequired)

			assert.Empty(t, saved)
			assert.Same(t, c.stored, storage.record)
			assert.Empty(t, storage.actors, "a rejected save is not audited")
		})
	}
}

func TestSystemEmailSaveFailure(t *testing.T) {
	failure := errors.New("storage or encryption unavailable")
	for _, c := range []struct {
		name    string
		storage *memoryStorage
		sealer  *fakeKeyring
	}{
		{"storage", &memoryStorage{err: failure}, &fakeKeyring{}},
		{"encryption", &memoryStorage{}, &fakeKeyring{err: failure}},
	} {
		t.Run(c.name, func(t *testing.T) {
			saved, err := NewService(c.storage, c.sealer, func() time.Time { return testNow }).Save(t.Context(), adminID, inputWithSignIn())
			require.ErrorIs(t, err, failure)

			assert.Empty(t, saved)
			assert.Nil(t, c.storage.record)
		})
	}
}

func TestSystemEmailSettingsFailure(t *testing.T) {
	failure := errors.New("storage unavailable")

	settings, err := NewService(&memoryStorage{err: failure}, &fakeKeyring{}, func() time.Time { return testNow }).Settings(t.Context())
	require.ErrorIs(t, err, failure)

	assert.Nil(t, settings)
}

// Each rule that needs no saved state refuses its input with its own error,
// and input within every rule passes.
func TestSystemEmailValidateInput(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*Input)
		want   error
	}{
		{"sign-in with STARTTLS", func(*Input) {}, nil},
		{"sign-in with TLS", func(in *Input) { in.Security = SecurityTLS }, nil},
		{"no sign-in without TLS", func(in *Input) { in.Security, in.Username, in.Password = SecurityNone, "", sensitive.Text{} }, nil},
		{"lowest port", func(in *Input) { in.Port = 1 }, nil},
		{"highest port", func(in *Input) { in.Port = 65535 }, nil},
		{"port zero", func(in *Input) { in.Port = 0 }, errPort},
		{"port too large", func(in *Input) { in.Port = 65536 }, errPort},
		// The store saves the port as an int32, where this would read as 1.
		{"port wrapping past int32", func(in *Input) { in.Port = 1<<32 + 1 }, errPort},
		{"unknown security", func(in *Input) { in.Security = "ssl" }, errSecurity},
		{"no security", func(in *Input) { in.Security = "" }, errSecurity},
		{"username without TLS", func(in *Input) { in.Security = SecurityNone }, ErrCleartextUsername},
		{"control in host", func(in *Input) { in.Host = "smtp.example.com\r\nRCPT TO:<x@example.net>" }, ErrInvalidHost},
		{"control in username", func(in *Input) { in.Username = "amplop\x00admin" }, ErrInvalidUsername},
		{"control in password", func(in *Input) { in.Password = sensitive.NewText("app\x00password") }, ErrInvalidPassword},
		{"password of 255 bytes", func(in *Input) { in.Password = sensitive.NewText(strings.Repeat("é", 127) + "a") }, nil},
		{"password of 256 bytes", func(in *Input) { in.Password = sensitive.NewText(strings.Repeat("é", 128)) }, ErrInvalidPassword},
		{"control in from name", func(in *Input) { in.FromName = "amplop\u0085" }, ErrInvalidFromName},
		{"password without username", func(in *Input) { in.Username = "" }, ErrPasswordWithoutUsername},
	} {
		t.Run(c.name, func(t *testing.T) {
			input := inputWithSignIn()
			c.change(&input)

			err := validateInput(input)

			assert.Equal(t, c.want, err)
		})
	}
}
