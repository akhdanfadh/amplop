# Identity

Accounts, sign-in, two-factor authentication, registration, and system email, one folder per feature, or per piece that several features share, in four groups:

- **Signing in.** `auth/`, `password-reset/`.
  `password-from-link/` holds the page of an emailed link that sets a password, which `password-reset/` and `registration/` share: each brings its own operation, schema, and words.
  It has a folder of its own since neither of them owns it.
- **A member's own security.** `security/` puts the Security page together from `email-verification/`, `totp/` and `sessions/`.
- **This amplop.** `members/`, `registration/`, `system-email/`: the settings only administrators have.
  `registration/` also holds the visitor's `/register` and `/register/complete` pages.
- **First setup.** `setup/`, and `setup-reminder/`, the banners for each setup step the signed-in member owes.

## The first administrator

`/setup`'s form (`SetupForm`) creates the first administrator, and the server signs them in with a session that may only set up two-factor authentication.
`SetupGate` then leaves `/setup` for `/`, and `_app`'s guard sends that session on to `/two-factor-setup`, where `SetupDoneNotice` shows.

## Left for later

A 403 on an administrator's page is an ordinary failure: no administrator loses the role while signed in today.
A feature that adds a way to lose it, e.g. a role change, decides what an open page does then.
