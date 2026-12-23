// Package config reads process settings from environment variables,
// through [os.Getenv] or any lookup a test passes to [Parse].
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"amplop/internal/infra/postgres"
	"amplop/internal/util/encryption"
	"amplop/internal/util/sensitive"
)

const (
	envHTTPAddr     = "AMPLOP_HTTP_ADDR"
	defaultHTTPAddr = "127.0.0.1:8080"

	envRole = "AMPLOP_ROLE"

	envEncryptionKeys = "AMPLOP_ENCRYPTION_KEYS"

	envDatabaseURL      = "AMPLOP_DATABASE_URL"
	envDatabasePassword = "AMPLOP_DATABASE_PASSWORD"
	envTrustedProxies   = "AMPLOP_TRUSTED_PROXIES"

	envSetupToken = "AMPLOP_SETUP_TOKEN"
	// minSetupTokenLength is amplop's own floor against a short, guessable
	// token; openssl rand -base64 32 gives 44 characters.
	minSetupTokenLength = 32

	envPublicURL = "AMPLOP_PUBLIC_URL"

	envSearchURL = "AMPLOP_MEILISEARCH_URL"
	envSearchKey = "AMPLOP_MEILISEARCH_KEY"

	envS3Endpoint        = "AMPLOP_S3_ENDPOINT"
	envS3AccessKeyID     = "AMPLOP_S3_ACCESS_KEY_ID"
	envS3SecretAccessKey = "AMPLOP_S3_SECRET_ACCESS_KEY"

	envWorkerName     = "AMPLOP_WORKER_NAME"
	defaultWorkerName = "worker"
	// maxWorkerName and [notWorkerNameRune] are amplop's own limits: DBOS
	// stores any text as an executor ID.
	maxWorkerName = 64

	// bucket holds all of amplop's message content; a copy that runs jobs
	// creates it.
	bucket = "amplop"

	// indexPrefix starts the name of each member's search index, which
	// ends with the member's user ID, e.g. messages_42.
	indexPrefix = "messages_"

	envGoogleClientID     = "AMPLOP_GOOGLE_CLIENT_ID"
	envGoogleClientSecret = "AMPLOP_GOOGLE_CLIENT_SECRET"
	envGoogleBaseURL      = "AMPLOP_GOOGLE_BASE_URL"
)

// errNoDatabaseURL has no default on purpose: a server deployed without
// the setting must stop, not try a local database.
var errNoDatabaseURL = errors.New(envDatabaseURL + " is required, e.g. postgres://user@127.0.0.1:5432/amplop")

// Errors for an unusable database address. None includes the value or
// pgx's text, which may quote it.
var (
	errDatabaseURLPassword = errors.New(envDatabaseURL + " must not hold a password or sslpassword, and its database name no @, where a misplaced password lands: set the password in " + envDatabasePassword + ", a client key's in PGSSLPASSWORD")
	errDatabaseURLShape    = errors.New(envDatabaseURL + " must be a PostgreSQL URL or keyword=value text with only the keys backend/README.md's Configuration lists, e.g. postgres://user@127.0.0.1:5432/amplop; a file it names or a PG* variable may also be unreadable, which psql shows")
)

// Errors for an unusable public URL. None includes the value.
var (
	errNoPublicURL     = errors.New(envPublicURL + " is required: the address users open amplop at, e.g. https://mail.example.com")
	errPublicURLScheme = errors.New(envPublicURL + " must use https, or http only for localhost and loopback addresses")
	errPublicURLShape  = errors.New(envPublicURL + " must be only a scheme, a host name or IP address, and an optional port, e.g. https://mail.example.com")
)

// Errors for an unusable object store endpoint. None includes the value.
var (
	errNoS3Endpoint    = errors.New(envS3Endpoint + " is required: the S3 service that holds message content, e.g. http://127.0.0.1:8333")
	errS3EndpointShape = errors.New(envS3Endpoint + " must be only http or https, a host, and an optional port, e.g. http://seaweedfs:8333")
)

// Errors for unusable Google settings. None includes a value.
var (
	errGoogleClientPair   = errors.New(envGoogleClientID + " and " + envGoogleClientSecret + " must be set together; leave both empty to not offer Gmail")
	errGoogleBaseNoClient = errors.New(envGoogleBaseURL + " needs " + envGoogleClientID + " and " + envGoogleClientSecret)
	errGoogleBaseURLHost  = errors.New(envGoogleBaseURL + " must be an http or https address on this machine, e.g. http://127.0.0.1:4000: it points amplop at a local emulator, never at another server")
	errGoogleBaseURLShape = errors.New(envGoogleBaseURL + " must be only a scheme, localhost or a loopback address, and an optional port, e.g. http://127.0.0.1:4000")
)

// Errors [parseOrigin] returns; each caller names its own setting instead.
var (
	errOriginScheme = errors.New("scheme not allowed")
	errOriginShape  = errors.New("not an origin")
)

// Role is the part of amplop a copy of amplop start runs.
type Role string

// The roles, as AMPLOP_ROLE names them.
const (
	// RoleAll answers the API and runs background work.
	RoleAll Role = "all"
	// RoleAPI answers the API and saves background work for another copy.
	RoleAPI Role = "api"
	// RoleWorker runs background work and answers only health checks.
	RoleWorker Role = "worker"
)

// Config holds the settings of amplop start.
type Config struct {
	Database       postgres.Settings   // where PostgreSQL is and how to sign in
	Encryption     *encryption.Keyring // validated keys for stored secrets
	Google         *Google             // nil: Gmail is not offered
	HashMemory     int64               // KiB the password hashes in progress may use, which identity.New takes; no variable sets it
	HTTPAddr       string              // host:port the copy listens on, e.g. 0.0.0.0:8080
	PublicURL      *url.URL            // where users open amplop: scheme, host, and port only
	RequestTimeout time.Duration       // each request's time, which httpapi's Options.RequestTimeout takes; no variable sets it
	Role           Role                // the part of amplop the copy runs
	S3             S3                  // where message content is kept
	Search         Search              // where Meilisearch answers
	SetupToken     sensitive.Text      // empty disables first-admin setup
	TrustedProxies []string            // CIDRs; empty ignores forwarded client addresses
	WorkerName     string              // the name a copy that runs background work resumes its unfinished work under
}

// Search names the Meilisearch server members search and the key amplop
// signs in with.
type Search struct {
	URL         string         // the server's origin, without a trailing slash
	Key         sensitive.Text // Meilisearch's master key
	IndexPrefix string         // starts each member's index name; no variable sets it
}

// Google holds the OAuth client members connect Gmail accounts with.
type Google struct {
	ClientID     string
	ClientSecret sensitive.Text
	// BaseURL is one server on this machine that answers for Google, e.g.
	// the emulator, with the emulator's paths: scheme, host, and port only.
	// Nil means Google's own hosts.
	BaseURL *url.URL
}

// S3 names the S3-compatible service that holds message content and the
// keys amplop signs in with.
type S3 struct {
	Endpoint        *url.URL // scheme, host, and port only, e.g. http://seaweedfs:8333
	AccessKeyID     string
	SecretAccessKey sensitive.Text
	Bucket          string // holds all of amplop's content; no variable sets it
}

// Load reads the settings from the process's environment, as [Parse] does.
func Load() (Config, error) {
	return Parse(os.Getenv)
}

// Parse reads the settings from getenv, which returns a variable's value,
// e.g. [os.Getenv]. Encryption keys, the public URL, the object store, the
// database, and the search index are required; optional settings use
// defaults, and the settings no variable sets take amplop's values. It
// returns an error naming the first setting that is missing or unusable,
// without its value.
func Parse(getenv func(string) string) (Config, error) {
	addr, err := httpAddr(getenv)
	if err != nil {
		return Config{}, err
	}
	role, err := parseRole(getenv)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		HTTPAddr: addr,
		Role:     role,
	}

	// Count characters, not bytes, and keep the token out of errors.
	token := getenv(envSetupToken)
	if token != "" && utf8.RuneCountInString(token) < minSetupTokenLength {
		return Config{}, fmt.Errorf("%s must be at least %d characters", envSetupToken, minSetupTokenLength)
	}
	cfg.SetupToken = sensitive.NewText(token)

	if value := strings.TrimSpace(getenv(envTrustedProxies)); value != "" {
		for entry := range strings.SplitSeq(value, ",") {
			cidr := strings.TrimSpace(entry)
			if _, _, err := net.ParseCIDR(cidr); err != nil {
				return Config{}, fmt.Errorf("%s must be a comma-separated list of CIDRs", envTrustedProxies)
			}
			cfg.TrustedProxies = append(cfg.TrustedProxies, cidr)
		}
	}

	cfg.PublicURL, err = parsePublicURL(getenv(envPublicURL))
	if err != nil {
		return Config{}, err
	}

	cfg.Google, err = googleSettings(getenv)
	if err != nil {
		return Config{}, err
	}

	cfg.Encryption, err = encryptionKeys(getenv)
	if err != nil {
		return Config{}, err
	}

	cfg.S3, err = s3Settings(getenv)
	if err != nil {
		return Config{}, err
	}

	cfg.Database, err = database(getenv)
	if err != nil {
		return Config{}, err
	}

	cfg.Search, err = searchIndex(getenv)
	if err != nil {
		return Config{}, err
	}

	cfg.WorkerName, err = workerName(getenv)
	if err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// s3Settings reads the S3 service that holds message content from getenv,
// which has no default. Returns an error naming the setting, without its
// value, if one is missing or the endpoint is not an origin.
func s3Settings(getenv func(string) string) (S3, error) {
	endpoint, err := parseS3Endpoint(getenv(envS3Endpoint))
	if err != nil {
		return S3{}, err
	}
	store := S3{
		Endpoint:    endpoint,
		AccessKeyID: getenv(envS3AccessKeyID),
		Bucket:      bucket,
	}
	secret := getenv(envS3SecretAccessKey)
	// Taken as they are otherwise: a space may belong to the key.
	if strings.TrimSpace(store.AccessKeyID) == "" {
		return S3{}, fmt.Errorf("%s is required", envS3AccessKeyID)
	}
	if strings.TrimSpace(secret) == "" {
		return S3{}, fmt.Errorf("%s is required", envS3SecretAccessKey)
	}
	store.SecretAccessKey = sensitive.NewText(secret)
	return store, nil
}

// parseS3Endpoint returns value as a URL with only an http or https
// scheme, a host, and an optional port. It returns an error naming
// AMPLOP_S3_ENDPOINT when value is empty or is not such an origin.
func parseS3Endpoint(value string) (*url.URL, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errNoS3Endpoint
	}
	// Plain http is for a store on a private network, as in Compose: SigV4
	// signs requests without sending the secret, but content travels
	// unencrypted. The SDK appends the bucket and key to the path
	// (path-style addressing), so the endpoint must be an origin alone.
	origin, err := parseOrigin(value, func(scheme string, _ bool) bool {
		return scheme == "http" || scheme == "https"
	})
	if err != nil {
		return nil, errS3EndpointShape
	}
	return origin, nil
}

// encryptionKeys reads the keys for stored secrets from getenv, which have
// no default. Returns an error naming the setting, without key material, if
// they are missing or malformed.
func encryptionKeys(getenv func(string) string) (*encryption.Keyring, error) {
	value := getenv(envEncryptionKeys)
	if strings.TrimSpace(value) == "" {
		return nil, fmt.Errorf("%s is required", envEncryptionKeys)
	}
	keys, err := encryption.New(value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envEncryptionKeys, err)
	}
	return keys, nil
}

// HTTPAddr reads the host:port amplop start listens on from the process's
// environment, or its default, for a command that needs no other setting.
// Returns an error naming the setting if the value is not host:port.
func HTTPAddr() (string, error) {
	return httpAddr(os.Getenv)
}

// httpAddr reads AMPLOP_HTTP_ADDR from getenv, or returns its default when
// it is empty. Returns an error naming the setting if the value is not
// host:port.
func httpAddr(getenv func(string) string) (string, error) {
	addr := getenv(envHTTPAddr)
	if addr == "" {
		addr = defaultHTTPAddr
	}
	// Fail with the variable name, not later at listen or dial time.
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return "", fmt.Errorf("%s: %w", envHTTPAddr, err)
	}
	return addr, nil
}

// Database reads the PostgreSQL settings from the process's environment,
// as [Parse] does, for a command that needs no other setting.
func Database() (postgres.Settings, error) {
	return database(os.Getenv)
}

// database reads the PostgreSQL address, which has no default, and the
// optional password from getenv. Returns an error naming the setting,
// without its value, if the address is missing, holds a password, or is
// otherwise unreadable.
func database(getenv func(string) string) (postgres.Settings, error) {
	url := getenv(envDatabaseURL)
	if url == "" {
		return postgres.Settings{}, errNoDatabaseURL
	}
	switch err := postgres.Validate(url); {
	case errors.Is(err, postgres.ErrURLPassword):
		return postgres.Settings{}, errDatabaseURLPassword
	case err != nil:
		return postgres.Settings{}, errDatabaseURLShape
	}
	// Taken as it is: a space may belong to the password.
	return postgres.Settings{URL: url, Password: sensitive.NewText(getenv(envDatabasePassword))}, nil
}

// Errors for unusable search index settings. None includes the value.
var (
	errNoSearchURL = errors.New(envSearchURL + " is required: where Meilisearch answers, e.g. http://127.0.0.1:7700")
	errSearchURL   = errors.New(envSearchURL + " must be http or https, a host, and an optional port, e.g. http://meilisearch:7700")
	errNoSearchKey = errors.New(envSearchKey + " is required: Meilisearch's master key")
)

// searchIndex reads where Meilisearch answers and its master key from
// getenv, which have no defaults. Returns an error naming the setting,
// without the key, if either is missing or the URL is not a server's
// address.
func searchIndex(getenv func(string) string) (Search, error) {
	address := strings.TrimSpace(getenv(envSearchURL))
	if address == "" {
		return Search{}, errNoSearchURL
	}
	// The client adds each API path to the address, so it must be the
	// server's origin alone, apart from one trailing slash.
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		strings.TrimSuffix(address, "/") != parsed.Scheme+"://"+parsed.Host {
		return Search{}, errSearchURL
	}
	key := getenv(envSearchKey)
	if key == "" {
		return Search{}, errNoSearchKey
	}
	return Search{URL: strings.TrimSuffix(address, "/"), Key: sensitive.NewText(key), IndexPrefix: indexPrefix}, nil
}

// errRole does not include the value.
var errRole = fmt.Errorf("%s must be %s, %s, or %s", envRole, RoleAll, RoleAPI, RoleWorker)

// parseRole reads the role from getenv, or [RoleAll] when it is empty.
// Returns an error naming the setting if the value is no role.
func parseRole(getenv func(string) string) (Role, error) {
	role := Role(getenv(envRole))
	switch role {
	case "":
		return RoleAll, nil
	case RoleAll, RoleAPI, RoleWorker:
		return role, nil
	}
	return "", errRole
}

// errWorkerName does not include the value.
var errWorkerName = fmt.Errorf("%s must be 1 to %d letters, digits, dots, hyphens, or underscores", envWorkerName, maxWorkerName)

// workerName reads the name a copy that runs background work resumes its
// unfinished work under from getenv, or its default. Returns an error
// naming the setting if the value is too long or has other characters.
func workerName(getenv func(string) string) (string, error) {
	name := getenv(envWorkerName)
	if name == "" {
		return defaultWorkerName, nil
	}
	if len(name) > maxWorkerName || strings.IndexFunc(name, notWorkerNameRune) >= 0 {
		return "", errWorkerName
	}
	return name, nil
}

// notWorkerNameRune reports whether r is not allowed in a worker name.
func notWorkerNameRune(r rune) bool {
	switch {
	case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		return false
	case r == '.', r == '-', r == '_':
		return false
	}
	return true
}

// parsePublicURL returns value as a URL with only a scheme, host, and
// optional port. It returns an error naming AMPLOP_PUBLIC_URL when value is
// empty or is not such an origin.
func parsePublicURL(value string) (*url.URL, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errNoPublicURL
	}
	// The session cookie is Secure, so a deployment needs https. Plain http on
	// localhost and loopback is for development; whether a browser keeps a
	// Secure cookie there depends on the browser.
	origin, err := parseOrigin(value, func(scheme string, loopback bool) bool {
		return scheme == "https" || (scheme == "http" && loopback)
	})
	switch {
	case errors.Is(err, errOriginScheme):
		return nil, errPublicURLScheme
	case err != nil:
		return nil, errPublicURLShape
	}
	return origin, nil
}

// googleSettings reads the Google OAuth client members connect Gmail
// accounts with from getenv. It returns nil when all three Google settings
// are empty, and an error naming the setting, without its value, when only
// one client setting is set, the base URL is set without a client, or the
// base URL is not an origin on this machine.
func googleSettings(getenv func(string) string) (*Google, error) {
	// A value pasted from Google's console can carry a trailing newline.
	id := strings.TrimSpace(getenv(envGoogleClientID))
	secret := strings.TrimSpace(getenv(envGoogleClientSecret))
	base := strings.TrimSpace(getenv(envGoogleBaseURL))
	switch {
	case id == "" && secret == "" && base == "":
		return nil, nil
	case id == "" && secret == "":
		return nil, errGoogleBaseNoClient
	case id == "" || secret == "":
		return nil, errGoogleClientPair
	}
	google := &Google{ClientID: id, ClientSecret: sensitive.NewText(secret)}
	if base == "" {
		return google, nil
	}
	// Only this machine: a mistyped or copied value must not send members'
	// authorization codes and refresh tokens to another server.
	origin, err := parseOrigin(base, func(scheme string, loopback bool) bool {
		return (scheme == "http" || scheme == "https") && loopback
	})
	switch {
	case errors.Is(err, errOriginScheme):
		return nil, errGoogleBaseURLHost
	case err != nil:
		return nil, errGoogleBaseURLShape
	}
	google.BaseURL = origin
	return google, nil
}

// parseOrigin returns value, a nonempty URL, with only a scheme, host, and
// optional port, in the host's standard spelling. schemeOK says whether the
// scheme fits the setting, given whether the host is localhost or a
// loopback address. It returns [errOriginScheme] when schemeOK refuses and
// [errOriginShape] when value is not such an origin.
func parseOrigin(value string, schemeOK func(scheme string, loopback bool) bool) (*url.URL, error) {
	parsed, err := url.Parse(value)
	if err != nil {
		return nil, errOriginShape
	}
	// Links and the EHLO name use one spelling of the host, so the loopback
	// check below reads the same one.
	host, hostOK := publicHost(parsed.Hostname())
	if !schemeOK(parsed.Scheme, hostOK && isLoopback(host)) {
		return nil, errOriginScheme
	}
	// Links are built by adding a path and a fragment, so the text must be the
	// origin alone, apart from one trailing slash. Comparing the whole text
	// also catches what url.URL does not keep, e.g. an empty "#".
	if !hostOK || !strings.EqualFold(strings.TrimSuffix(value, "/"), parsed.Scheme+"://"+parsed.Host) {
		return nil, errOriginShape
	}
	port := parsed.Port()
	if port != "" || strings.HasSuffix(parsed.Host, ":") {
		// TCP ports are 16 bits, and port 0 is reserved (RFC 6335).
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return nil, errOriginShape
		}
		// Written back as a number, :0443 becomes :443.
		port = strconv.FormatUint(number, 10)
	}
	// Rebuild the host from its standard spelling; an IPv6 address needs its
	// brackets back.
	switch {
	case port != "":
		host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		host = "[" + host + "]"
	}
	return &url.URL{Scheme: parsed.Scheme, Host: host}, nil
}

// hostNames converts a domain to lowercase ASCII with the IDNA2008 lookup
// rules (RFC 5891). It rejects labels other than letters, digits, and inner
// hyphens, labels outside 1 to 63 characters, and names over 253.
var hostNames = idna.New(idna.MapForLookup(), idna.StrictDomainName(true), idna.VerifyDNSLength(true))

// publicHost returns host in its standard spelling: an IP address as netip
// writes it, a domain in lowercase ASCII. It reports false for an IP address
// with a zone, an unspecified address, or an invalid domain.
func publicHost(host string) (string, bool) {
	if ip, err := netip.ParseAddr(host); err == nil {
		// A zone means something only on this machine, and an unspecified
		// address names no host.
		return ip.String(), ip.Zone() == "" && !ip.IsUnspecified()
	}
	// The host is also the SMTP client's EHLO name (RFC 5321 section 4.1.2), and
	// a mail client's link detection stops at characters a URL host allows.
	ascii, err := hostNames.ToASCII(host)
	return ascii, err == nil
}

// isLoopback reports whether host, as [publicHost] returns it, is localhost or
// a loopback IP address.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
