// Package totp enrolls authenticators, checks their codes and the backup codes
// under one limit, turns two-factor authentication off, and stops the offer to
// set it up.
package totp

import (
	"context"
	"encoding/base32"
	"net/netip"
	"time"

	"github.com/pquerna/otp"
	otptotp "github.com/pquerna/otp/totp"

	"amplop/internal/identity/account"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/encryption"
	"amplop/internal/util/sensitive"
)

// CodeDigits is how many digits an authenticator code has: RFC 4226
// section 4's minimum, and what authenticator apps default to.
const CodeDigits = 6

const (
	issuer            = "amplop"               // Identifies our service in the authenticator.
	period            = 30                     // RFC 6238 section 5.2: balance security and time to enter a code.
	secretSize        = 20                     // RFC 4226 section 4 recommends a 160-bit secret.
	encodedSecretSize = 32                     // Base32 represents 160 bits as 32 characters of 5 bits each.
	codeDigits        = otp.Digits(CodeDigits) // CodeDigits as the library takes it.
	algorithm         = otp.AlgorithmSHA1      // HMAC-SHA1 matches the default authenticator URI format.
)

// Service manages a member's authenticator: enrollment, status, backup-code
// replacement, turning it off, and stopping the offer to set it up.
type Service struct {
	storage   Storage
	passwords passwordVerifier
	verifier  *Verifier
	keys      *encryption.Keyring
	budget    *passwordhash.Budget
	now       func() time.Time
}

// passwordVerifier checks an account's password. It is session's service,
// which imports this package.
type passwordVerifier interface {
	VerifyPassword(ctx context.Context, user account.User, password sensitive.Text, addr netip.Addr) error
}

// New returns a Service that saves through storage, checks an account's
// password with passwords before it shows a secret, checks codes with
// verifier, seals and opens saved secrets with keys, takes the memory to
// hash backup codes from budget, and counts lifetimes by now.
func New(storage Storage, passwords passwordVerifier, verifier *Verifier, keys *encryption.Keyring, budget *passwordhash.Budget, now func() time.Time) *Service {
	return &Service{storage: storage, passwords: passwords, verifier: verifier, keys: keys, budget: budget, now: now}
}

type enrollment struct {
	secret sensitive.Text
	uri    sensitive.Text
}

// newEnrollment fixes authenticator settings and generates a fresh random secret.
// Only the enrollment operations may reveal the secret and URI to the member.
func newEnrollment(email string) (enrollment, error) {
	return generate(email, nil)
}

// existingEnrollment rebuilds the URI for secret, a base32 secret that
// [newEnrollment] made, so continuing an enrollment shows the same authenticator
// entry.
func existingEnrollment(email string, secret sensitive.Text) (enrollment, error) {
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret.Reveal())
	if err != nil || len(raw) != secretSize {
		return enrollment{}, errSecret
	}
	return generate(email, raw)
}

// generate returns the enrollment for raw, or for a fresh random secret when
// raw is nil.
func generate(email string, raw []byte) (enrollment, error) {
	key, err := otptotp.Generate(otptotp.GenerateOpts{
		Issuer:      issuer,
		AccountName: email,
		Period:      period,
		SecretSize:  secretSize,
		Secret:      raw,
		Digits:      codeDigits,
		Algorithm:   algorithm,
	})
	if err != nil {
		return enrollment{}, err
	}
	return enrollment{secret: sensitive.NewText(key.Secret()), uri: sensitive.NewText(key.URL())}, nil
}
