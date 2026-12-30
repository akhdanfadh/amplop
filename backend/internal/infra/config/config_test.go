package config

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/testkit/deployimage"
	"amplop/internal/util/sensitive"
)

const (
	testEncryptionKeys = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	testPublicURL      = "https://mail.example.com"

	testDatabaseURL = "postgres://u@db:5432/amplop"
	testSearchURL   = "http://meilisearch:7700"
	testSearchKey   = "a-test-master-key"
)

// TestMain leaves out the PG* variables of the shell that runs the tests:
// pgx reads them while it checks the database address, so a developer's
// own, e.g. PGSSLMODE, would change what [Parse] returns.
func TestMain(m *testing.M) {
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.HasPrefix(name, "PG") {
			continue
		}
		if err := os.Unsetenv(name); err != nil {
			log.Fatal(err)
		}
	}
	os.Exit(m.Run())
}

// env is an environment for [Parse]: a variable it lacks reads as empty.
type env map[string]string

// get returns the variable name's value, as [os.Getenv] does.
func (e env) get(name string) string {
	return e[name]
}

// validEnv returns every setting [Parse] requires, each valid, so a test
// sets only the one it checks.
func validEnv() env {
	return env{
		envEncryptionKeys: testEncryptionKeys,
		envPublicURL:      testPublicURL,
		envDatabaseURL:    testDatabaseURL,
		envSearchURL:      testSearchURL,
		envSearchKey:      testSearchKey,
	}
}

func TestParseDefault(t *testing.T) {
	cfg, err := Parse(validEnv().get)
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:8080", cfg.HTTPAddr)
	assert.Equal(t, RoleAll, cfg.Role)
	assert.Equal(t, "worker", cfg.WorkerName)
	assert.Equal(t, "/var/lib/amplop/content", cfg.ContentFolder)
	assert.Empty(t, cfg.TrustedProxies)
	assert.Empty(t, cfg.SetupToken.Reveal())
}

// The settings no variable sets take amplop's values.
func TestParseFixed(t *testing.T) {
	cfg, err := Parse(validEnv().get)
	require.NoError(t, err)

	assert.Equal(t, "messages_", cfg.Search.IndexPrefix)
}

// HTTPAddr reads the copy's address alone, as amplop check-health does, and
// defaults to the loopback interface.
func TestHTTPAddrDefault(t *testing.T) {
	t.Setenv("AMPLOP_HTTP_ADDR", "")

	addr, err := HTTPAddr()
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:8080", addr)
}

func TestParseAddr(t *testing.T) {
	e := validEnv()
	e[envHTTPAddr] = "0.0.0.0:9090"

	cfg, err := Parse(e.get)
	require.NoError(t, err)

	assert.Equal(t, "0.0.0.0:9090", cfg.HTTPAddr)
}

func TestParseBadAddr(t *testing.T) {
	e := validEnv()
	e[envHTTPAddr] = "localhost"

	_, err := Parse(e.get)

	require.ErrorContains(t, err, envHTTPAddr)
}

func TestParseTrustedProxies(t *testing.T) {
	cases := []struct {
		value string
		want  []string
	}{
		{"", nil},
		{" \t ", nil},
		{"127.0.0.1/32", []string{"127.0.0.1/32"}},
		{"::1/128", []string{"::1/128"}},
		{" 10.0.0.0/8, ::1/128 ", []string{"10.0.0.0/8", "::1/128"}},
	}
	for _, c := range cases {
		t.Run(c.value, func(t *testing.T) {
			e := validEnv()
			e[envTrustedProxies] = c.value

			cfg, err := Parse(e.get)
			require.NoError(t, err)

			assert.Equal(t, c.want, cfg.TrustedProxies)
		})
	}
}

func TestParseBadTrustedProxies(t *testing.T) {
	for _, value := range []string{"localhost", "127.0.0.1", "10.0.0.0/33", "::1/129", "10.0.0.0/8,", ",10.0.0.0/8", "10.0.0.0/8, ,::1/128"} {
		t.Run(value, func(t *testing.T) {
			e := validEnv()
			e[envTrustedProxies] = value

			_, err := Parse(e.get)

			require.ErrorContains(t, err, envTrustedProxies)
		})
	}
}

func TestParseSetupToken(t *testing.T) {
	cases := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"minimum", strings.Repeat("s", 32)},
		{"longer", strings.Repeat("s", 64)},
		{"Unicode", strings.Repeat("\u00e9", 32)},
		{"preserve spaces", " " + strings.Repeat("s", 30) + " "},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := validEnv()
			e[envSetupToken] = c.token

			cfg, err := Parse(e.get)
			require.NoError(t, err)

			assert.Equal(t, c.token, cfg.SetupToken.Reveal())
		})
	}
}

func TestParseShortSetupToken(t *testing.T) {
	cases := []struct {
		name  string
		token string
	}{
		{"short", "short-test-setup-token"},
		{"below minimum", strings.Repeat("s", 31)},
		{"Unicode below minimum", strings.Repeat("\u00e9", 31)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := validEnv()
			e[envSetupToken] = c.token

			cfg, err := Parse(e.get)

			require.EqualError(t, err, "AMPLOP_SETUP_TOKEN must be at least 32 characters")
			assert.Empty(t, cfg.SetupToken.Reveal())
			assert.NotContains(t, err.Error(), c.token)
		})
	}
}

// Parse reads the database and the search index with the other settings.
// The database password is taken as it is, with no escaping.
func TestParseDatabaseAndSearch(t *testing.T) {
	e := validEnv()
	e[envDatabasePassword] = " a#b?c@d/e:f "
	e[envSearchURL] = "http://meilisearch:7700/"

	cfg, err := Parse(e.get)
	require.NoError(t, err)

	assert.Equal(t, testDatabaseURL, cfg.Database.URL)
	assert.Equal(t, " a#b?c@d/e:f ", cfg.Database.Password.Reveal())
	assert.Equal(t, Search{URL: "http://meilisearch:7700", Key: sensitive.NewText(testSearchKey), IndexPrefix: "messages_"}, cfg.Search)
}

// Parse stops without the database or the search index, naming the
// missing setting; the database has no default, so a server deployed
// without it never tries a local one.
func TestParseDatabaseAndSearchRequired(t *testing.T) {
	for _, name := range []string{envDatabaseURL, envSearchURL, envSearchKey} {
		t.Run(name, func(t *testing.T) {
			e := validEnv()
			delete(e, name)

			_, err := Parse(e.get)

			require.ErrorContains(t, err, name)
		})
	}
}

// A password or a client key's passphrase in the database address stops
// Parse, in every spelling pgx reads, with an error that names the
// password's own setting and holds no part of it.
func TestParseDatabaseURLPassword(t *testing.T) {
	const secret = "S3CRETpart"
	cases := map[string]string{
		"before the host":           "postgres://u:" + secret + "@db:5432/amplop",
		"before the host, with #":   "postgres://u:pa#" + secret + "@db:5432/amplop",
		"before the host, with ?":   "postgres://u:pa?" + secret + "@db:5432/amplop",
		"query key":                 "postgres://u@db:5432/amplop?password=" + secret,
		"percent-encoded query key": "postgres://u@db:5432/amplop?pass%77ord=" + secret,
		"sslpassword":               "postgres://u@db:5432/amplop?sslpassword=" + secret,
		"keyword":                   "host=db user=u dbname=amplop password=" + secret,
		"keyword, quoted":           "host=db user=u dbname=amplop password='a " + secret + "'",
		"keyword, spaced":           "host=db user=u dbname=amplop password = " + secret,
		"keyword sslpassword":       "host=db user=u dbname=amplop sslpassword=" + secret,
		// pgx ends the user info at a / before the @, so the password
		// lands in the database name.
		"before the host, from /":        "postgres://u:/" + secret + "@db:5432/amplop",
		"before the host, digits then /": "postgres://u:2024/" + secret + "@db:5432/amplop",
		// libpq expands a URL in dbname; pgx takes it as the name.
		"URL in dbname": "host=db dbname=postgres://u:" + secret + "@db/amplop",
		// pgx ends the user name at neither colon, so the password stays in
		// it.
		"in the user name":         "postgres://u%3A" + secret + "@db:5432/amplop",
		"in the keyword user name": "host=db user=u:" + secret + " dbname=amplop",
		// pgx ends the user name at the first @, so a password between two
		// lands in the host.
		"in the host":         "postgres://u@" + secret + "@db:5432/amplop",
		"in the keyword host": "host=" + secret + "@db user=u dbname=amplop",
		"in the second host":  "host=db," + secret + "@db2 user=u dbname=amplop",
	}
	for name, address := range cases {
		t.Run(name, func(t *testing.T) {
			e := validEnv()
			e[envDatabaseURL] = address

			_, err := Parse(e.get)

			require.ErrorIs(t, err, errDatabaseURLPassword)
			assert.Contains(t, err.Error(), envDatabasePassword)
			assert.NotContains(t, err.Error(), secret)
		})
	}
}

// The path of a socket's folder may hold an @, which stops Parse in a host
// name.
func TestParseDatabaseURLSocket(t *testing.T) {
	// Given
	const address = "host=/run/a@b user=u dbname=amplop"
	e := validEnv()
	e[envDatabaseURL] = address

	// When
	cfg, err := Parse(e.get)

	// Then
	require.NoError(t, err)
	assert.Equal(t, address, cfg.Database.URL)
}

// An address pgx cannot read, or with a key amplop does not allow, stops
// Parse with an error that names the setting and holds no part of it.
func TestParseBadDatabaseURL(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.crt")
	cases := map[string]string{
		"bare setting":    "postgres://u@db:5432/amplop?search_path=S3CRETpart",
		"unknown keyword": "host=db user=u S3CRETpart=x",
		"bad port":        "postgres://u@db:S3CRETpart/amplop",
		"unreadable file": "postgres://u@db:5432/amplop?sslmode=verify-full&sslrootcert=" + missing,
		"bad pool value":  "postgres://u@db:5432/amplop?pool_max_conns=S3CRETpart",
		"bad pgx value":   "postgres://u@db:5432/amplop?default_query_exec_mode=S3CRETpart",
	}
	for name, address := range cases {
		t.Run(name, func(t *testing.T) {
			e := validEnv()
			e[envDatabaseURL] = address

			_, err := Parse(e.get)

			require.ErrorIs(t, err, errDatabaseURLShape)
			assert.NotContains(t, err.Error(), "S3CRETpart")
		})
	}
}

// Only true accepts a locale whose sort order an update can change; the
// default refuses one.
func TestParseUnsafeLocale(t *testing.T) {
	for value, want := range map[string]bool{"": false, "true": true} {
		t.Run("the value "+strconv.Quote(value), func(t *testing.T) {
			// Given
			e := validEnv()
			e[envUnsafeLocale] = value

			// When
			cfg, err := Parse(e.get)

			// Then
			require.NoError(t, err)
			assert.Equal(t, want, cfg.Database.AllowUnsafeLocale)
		})
	}
}

// Any other value stops Parse with an error that names the setting and not
// the value: a guess at what it means could accept a locale nobody meant to.
func TestParseBadUnsafeLocale(t *testing.T) {
	for _, value := range []string{"yes", "1", "TRUE", "false"} {
		t.Run(value+" is refused", func(t *testing.T) {
			// Given
			e := validEnv()
			e[envUnsafeLocale] = value

			// When
			_, err := Parse(e.get)

			// Then
			require.ErrorContains(t, err, envUnsafeLocale)
			assert.NotContains(t, err.Error(), value)
		})
	}
}

func TestParseEncryptionKeys(t *testing.T) {
	for _, value := range []string{"", "invalid-private-key", "bad-base64"} {
		t.Run(value, func(t *testing.T) {
			e := validEnv()
			e[envEncryptionKeys] = value

			cfg, err := Parse(e.get)

			require.ErrorContains(t, err, envEncryptionKeys)
			assert.Nil(t, cfg.Encryption)
			if value != "" {
				assert.NotContains(t, err.Error(), value)
			}
		})
	}
	t.Run("valid", func(t *testing.T) {
		cfg, err := Parse(validEnv().get)
		require.NoError(t, err)

		require.NotNil(t, cfg.Encryption)
		assert.Equal(t, "72cd6e8422c407fb", cfg.Encryption.Seal(sensitive.NewText("secret"), "totp:1").KeyID())
	})
}

// The IDs of lost keys are read as an operator may copy them.
func TestParseLostKeyIDs(t *testing.T) {
	for _, c := range []struct {
		name, value string
		want        []string
	}{
		{"none", "", nil},
		{"spaces alone are none", "  ", nil},
		{"one", "72cd6e8422c407fb", []string{"72cd6e8422c407fb"}},
		{"several, with spaces and capitals", " 72CD6E8422C407FB, 75877bb41d393b5f ", []string{"72cd6e8422c407fb", "75877bb41d393b5f"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			e := validEnv()
			e[envLostKeyIDs] = c.value

			// When
			cfg, err := Parse(e.get)

			// Then
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg.LostKeyIDs)
		})
	}
}

// The deployment's Compose file hands amplop the IDs of lost keys, which
// docker/.env may leave out. Without that line, setting them there would
// change nothing.
func TestLostKeyIDsDeployed(t *testing.T) {
	// When
	environment, err := deployimage.Environment("amplop")

	// Then
	require.NoError(t, err)
	assert.Equal(t, "${"+envLostKeyIDs+":-}", environment[envLostKeyIDs])
}

// Anything but IDs stops Parse with an error that names the setting and not
// the value, which may be a key pasted there by mistake.
func TestParseBadLostKeyIDs(t *testing.T) {
	for _, c := range []struct{ name, value string }{
		{"a key is refused", testEncryptionKeys},
		{"a yes is refused", "true"},
		{"half an ID is refused", "72cd6e84"},
		{"an ID with an empty one is refused", "72cd6e8422c407fb,"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			e := validEnv()
			e[envLostKeyIDs] = c.value

			// When
			_, err := Parse(e.get)

			// Then
			require.ErrorContains(t, err, envLostKeyIDs+": ")
			assert.NotContains(t, err.Error(), c.value)
		})
	}
}

func TestParsePublicURL(t *testing.T) {
	cases := []struct {
		value string
		want  string
	}{
		{"https://mail.example.com", "https://mail.example.com"},
		{"https://mail.example.com/", "https://mail.example.com"},
		{" https://mail.example.com ", "https://mail.example.com"},
		{"HTTPS://Mail.Example.com:8443", "https://mail.example.com:8443"},
		{"https://mäil.example.com", "https://xn--mil-qla.example.com"},
		{"https://mail.example.com:0443", "https://mail.example.com:443"},
		{"https://192.0.2.10", "https://192.0.2.10"},
		{"http://localhost:5173", "http://localhost:5173"},
		{"http://127.1.2.3", "http://127.1.2.3"},
		{"http://[::1]:5173/", "http://[::1]:5173"},
	}
	for _, c := range cases {
		t.Run(c.value, func(t *testing.T) {
			e := validEnv()
			e[envPublicURL] = c.value

			cfg, err := Parse(e.get)
			require.NoError(t, err)

			require.NotNil(t, cfg.PublicURL)
			assert.Equal(t, c.want, cfg.PublicURL.String())
		})
	}
}

func TestParseBadPublicURL(t *testing.T) {
	cases := []struct {
		value string
		want  string
	}{
		{"", "AMPLOP_PUBLIC_URL is required"},
		{"  ", "AMPLOP_PUBLIC_URL is required"},

		// https, or http only for a loopback host.
		{"mail.example.com", "AMPLOP_PUBLIC_URL must use https"},
		{"ftp://mail.example.com", "AMPLOP_PUBLIC_URL must use https"},
		{"http://mail.example.com", "AMPLOP_PUBLIC_URL must use https"},
		{"http://localhost.example.com", "AMPLOP_PUBLIC_URL must use https"},
		{"http://192.0.2.10", "AMPLOP_PUBLIC_URL must use https"},
		{"http://0.0.0.0:5173", "AMPLOP_PUBLIC_URL must use https"},

		// The origin alone.
		{"https:mail.example.com", "AMPLOP_PUBLIC_URL must be"},
		{"https://", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com/amplop", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com//", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com/?", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com?a=1", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com#", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com#top", "AMPLOP_PUBLIC_URL must be"},
		{"https://user:secret@mail.example.com", "AMPLOP_PUBLIC_URL must be"},

		// A host name, checked by idna.
		{`https://mail.example.com"<b>`, "AMPLOP_PUBLIC_URL must be"},
		{"https://mail_box.example.com", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com.", "AMPLOP_PUBLIC_URL must be"},

		// An IP address that names one host.
		{"https://0.0.0.0", "AMPLOP_PUBLIC_URL must be"},
		{"https://[::]", "AMPLOP_PUBLIC_URL must be"},
		{"https://[fe80::1%25en0]", "AMPLOP_PUBLIC_URL must be"},

		// A port from 1 to 65535.
		{"https://mail.example.com:", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com:0", "AMPLOP_PUBLIC_URL must be"},
		{"https://mail.example.com:65536", "AMPLOP_PUBLIC_URL must be"},
	}
	for _, c := range cases {
		t.Run(c.value, func(t *testing.T) {
			e := validEnv()
			e[envPublicURL] = c.value

			cfg, err := Parse(e.get)
			require.ErrorContains(t, err, c.want)

			assert.Nil(t, cfg.PublicURL)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

// googleEnv returns [validEnv] with the three Google settings.
func googleEnv(id, secret, base string) env {
	e := validEnv()
	e[envGoogleClientID] = id
	e[envGoogleClientSecret] = secret
	e[envGoogleBaseURL] = base
	return e
}

func TestParseGoogleUnset(t *testing.T) {
	cfg, err := Parse(googleEnv("", " ", "").get)
	require.NoError(t, err)

	assert.Nil(t, cfg.Google)
}

func TestParseGoogle(t *testing.T) {
	cfg, err := Parse(googleEnv(" amplop.apps.googleusercontent.com\n", "client-secret\n", "").get)
	require.NoError(t, err)

	require.NotNil(t, cfg.Google)
	assert.Equal(t, "amplop.apps.googleusercontent.com", cfg.Google.ClientID)
	assert.Equal(t, "client-secret", cfg.Google.ClientSecret.Reveal())
	assert.Nil(t, cfg.Google.BaseURL)
}

func TestParseGoogleBaseURL(t *testing.T) {
	cases := []struct {
		value string
		want  string
	}{
		{"http://localhost:4000", "http://localhost:4000"},
		{"http://LocalHost:4000/", "http://localhost:4000"},
		{"https://127.0.0.1:4443", "https://127.0.0.1:4443"},
		{"http://127.9.9.9", "http://127.9.9.9"},
		{"http://[::1]:4000", "http://[::1]:4000"},
	}
	for _, c := range cases {
		t.Run(c.value, func(t *testing.T) {
			cfg, err := Parse(googleEnv("id", "secret", c.value).get)
			require.NoError(t, err)

			require.NotNil(t, cfg.Google)
			require.NotNil(t, cfg.Google.BaseURL)
			assert.Equal(t, c.want, cfg.Google.BaseURL.String())
		})
	}
}

func TestParseBadGoogle(t *testing.T) {
	cases := []struct {
		name             string
		id, secret, base string
		want             string
	}{
		{"id alone", "client-id-x", "", "", "must be set together"},
		{"secret alone", "", "client-secret-x", "", "must be set together"},
		{"base alone", "", "", "http://localhost:4000", "AMPLOP_GOOGLE_BASE_URL needs"},

		// Another machine, or not http.
		{"remote https", "client-id-x", "client-secret-x", "https://oauth2.googleapis.com", "must be an http or https address on this machine"},
		{"remote ip", "client-id-x", "client-secret-x", "http://192.0.2.10:4000", "must be an http or https address on this machine"},
		{"lookalike", "client-id-x", "client-secret-x", "http://localhost.example.com", "must be an http or https address on this machine"},
		{"unspecified", "client-id-x", "client-secret-x", "http://0.0.0.0:4000", "must be an http or https address on this machine"},
		{"no scheme", "client-id-x", "client-secret-x", "localhost:4000", "must be an http or https address on this machine"},
		{"ftp", "client-id-x", "client-secret-x", "ftp://localhost", "must be an http or https address on this machine"},

		// The origin alone.
		{"path", "client-id-x", "client-secret-x", "http://localhost:4000/google", "AMPLOP_GOOGLE_BASE_URL must be only"},
		{"query", "client-id-x", "client-secret-x", "http://localhost:4000?x=1", "AMPLOP_GOOGLE_BASE_URL must be only"},
		{"user info", "client-id-x", "client-secret-x", "http://user:secret@localhost:4000", "AMPLOP_GOOGLE_BASE_URL must be only"},
		{"port", "client-id-x", "client-secret-x", "http://localhost:0", "AMPLOP_GOOGLE_BASE_URL must be only"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Parse(googleEnv(c.id, c.secret, c.base).get)
			require.ErrorContains(t, err, c.want)

			assert.Nil(t, cfg.Google)
			// Errors name settings, never their values.
			for _, value := range []string{c.id, c.secret, c.base} {
				if value != "" {
					assert.NotContains(t, err.Error(), value)
				}
			}
		})
	}
}

// Each role is read as written.
func TestParseRole(t *testing.T) {
	cases := map[string]Role{"all": RoleAll, "api": RoleAPI, "worker": RoleWorker}
	for value, want := range cases {
		t.Run(value, func(t *testing.T) {
			e := validEnv()
			e[envRole] = value

			cfg, err := Parse(e.get)
			require.NoError(t, err)

			assert.Equal(t, want, cfg.Role)
		})
	}
}

// Any other value stops every role and names the setting, without the
// value.
func TestParseBadRole(t *testing.T) {
	for _, value := range []string{"serve", "API", "All ", "all,worker"} {
		t.Run(value, func(t *testing.T) {
			e := validEnv()
			e[envRole] = value

			_, err := Parse(e.get)

			require.ErrorContains(t, err, envRole)
			assert.NotContains(t, err.Error(), value)
		})
	}
}

// The stop delay is a time with its unit, and nothing or zero is none.
func TestParseStopDelay(t *testing.T) {
	cases := map[string]time.Duration{"": 0, "0": 0, "15s": 15 * time.Second, "1m30s": 90 * time.Second}
	for value, want := range cases {
		t.Run(value, func(t *testing.T) {
			// Given
			e := validEnv()
			e[envStopDelay] = value

			// When
			cfg, err := Parse(e.get)

			// Then
			require.NoError(t, err)
			assert.Equal(t, want, cfg.StopDelay)
		})
	}
}

// Any other value stops every role and names the setting, without the
// value: a number alone says no unit, and a stop cannot wait less than no
// time.
func TestParseBadStopDelay(t *testing.T) {
	for _, value := range []string{"15", "-1s", "soon", " "} {
		t.Run(value, func(t *testing.T) {
			// Given
			e := validEnv()
			e[envStopDelay] = value

			// When
			_, err := Parse(e.get)

			// Then
			require.EqualError(t, err, errStopDelay.Error())
		})
	}
}

// Without a setting the name is "worker", so a replaced copy resumes the
// work its predecessor left unfinished. A valid name is read in the api
// role too, which runs no background work.
func TestParseWorkerName(t *testing.T) {
	cases := map[string]string{"": "worker", "worker-2": "worker-2", "a.b_C9": "a.b_C9"}
	for value, want := range cases {
		t.Run(value, func(t *testing.T) {
			e := validEnv()
			e[envWorkerName] = value
			e[envRole] = string(RoleAPI)

			cfg, err := Parse(e.get)
			require.NoError(t, err)

			assert.Equal(t, want, cfg.WorkerName)
		})
	}
}

// A name that is too long or has other characters stops the api role too,
// which runs no background work, and names the setting.
func TestParseBadWorkerName(t *testing.T) {
	for _, value := range []string{" ", "worker 2", "w/1", "w\n", strings.Repeat("w", 65)} {
		t.Run(value, func(t *testing.T) {
			e := validEnv()
			e[envWorkerName] = value
			e[envRole] = string(RoleAPI)

			_, err := Parse(e.get)

			require.ErrorContains(t, err, envWorkerName)
		})
	}
}

func TestParseSearchIndex(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:7700":      "http://127.0.0.1:7700",
		" http://meilisearch:7700/ ": "http://meilisearch:7700",
		"https://search.example.com": "https://search.example.com",
	}
	for value, want := range cases {
		t.Run(value, func(t *testing.T) {
			e := validEnv()
			e[envSearchURL] = value

			cfg, err := Parse(e.get)
			require.NoError(t, err)

			assert.Equal(t, want, cfg.Search.URL)
			assert.Equal(t, testSearchKey, cfg.Search.Key.Reveal())
		})
	}
}

// Neither setting has a default, and an error never shows the key.
func TestParseBadSearchIndex(t *testing.T) {
	const key = "a-test-master-key"
	cases := map[string]struct{ address, key, want string }{
		"no address":   {"", key, envSearchURL},
		"no scheme":    {"meilisearch:7700", key, envSearchURL},
		"other scheme": {"ftp://meilisearch:7700", key, envSearchURL},
		"no host":      {"http://", key, envSearchURL},
		"path":         {"http://meilisearch:7700/search", key, envSearchURL},
		"query":        {"http://meilisearch:7700?a=1", key, envSearchURL},
		"user":         {"http://" + key + "@meilisearch:7700", key, envSearchURL},
		"no key":       {"http://meilisearch:7700", "", envSearchKey},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := validEnv()
			e[envSearchURL] = c.address
			e[envSearchKey] = c.key

			_, err := Parse(e.get)

			require.ErrorContains(t, err, c.want)
			assert.NotContains(t, err.Error(), key)
		})
	}
}

func TestParseContentFolder(t *testing.T) {
	// Given a folder of the operator's own.
	e := validEnv()
	e[envContentFolder] = "/mnt/mail"

	// When the settings are read.
	cfg, err := Parse(e.get)

	// Then it is that folder.
	require.NoError(t, err)
	assert.Equal(t, "/mnt/mail", cfg.ContentFolder)
}

// A relative folder is refused, without its value: it would be another
// folder from each folder amplop is started in.
func TestParseRelativeContentFolder(t *testing.T) {
	// Given a relative folder.
	e := validEnv()
	e[envContentFolder] = "data/content"

	// When the settings are read.
	_, err := Parse(e.get)

	// Then the error names the setting alone.
	require.ErrorContains(t, err, "AMPLOP_CONTENT_FOLDER must be an absolute path")
	assert.NotContains(t, err.Error(), "data/content")
}
