# Two-factor authentication

Package `totp` enrolls an authenticator, checks its codes and the backup codes, replaces those, turns two-factor authentication off, and stops the offer to set it up.
This file covers what spans more than one file; each file's comments cover the rest.

## Why the code check is a type of its own

Sign-in's code step needs the code check, and two-factor needs sign-in's password check.
So `internal/identity` builds them in this order: `Verifier`, then `session.Service`, which takes it, then `Service`, which takes both.
`session` imports this package, so this package cannot import it back: it declares `passwordVerifier`, an interface of the one method it needs.

## The OTP library

Checked at `github.com/pquerna/otp` v1.5.0 on 2026-10-29: its release includes the fix that uses `io.ReadFull` when generating random secrets.
Maintenance is infrequent: the repository's latest commit was dated 2025-08-07.
GitHub listed no published advisories; OSV returned no known vulnerabilities for v1.5.0.
These checks do not establish that the package has no defects.

- Source and releases: https://github.com/pquerna/otp
- Advisories: https://github.com/pquerna/otp/security/advisories
- Version query: https://api.osv.dev/v1/query
- Counter verification: https://pkg.go.dev/github.com/pquerna/otp@v1.5.0/hotp#ValidateCustom
- Test vectors: https://www.rfc-editor.org/rfc/rfc6238#appendix-B

amplop takes two things from it: `otptotp.Generate` makes a new secret and its URI, and `hotp.ValidateCustom` compares a code with one time step.
Which steps are tried, the refusal of a code already used, and the limit on attempts are `Verifier`'s own.

## How an enrollment runs

```mermaid
sequenceDiagram
    participant B as Browser
    participant H as identityapi
    participant T as totp.Service
    participant V as totp.Verifier
    participant S as session.Service
    B->>H: POST /totp with the password
    H->>T: StartEnrollment
    T->>S: VerifyPassword
    T-->>B: the secret and its URI
    B->>H: POST /totp/enrollment/code with a code
    H->>T: VerifyEnrollmentCode
    T->>V: Reserve, then Attempt.Verify
    T-->>B: backup codes and a one-time token
    B->>H: POST /totp/enrollment/finish with the token
    H->>S: FinishEnrollment
    S-->>B: two-factor on, and a new session cookie
```

The finish is `session`'s, because it replaces the browser's session and ends the others, and making a session's secret is private to that package.

A setup's secret and backup codes are shown only to the session that started it, and a reload keeps that session.
