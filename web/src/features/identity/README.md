# Identity

Accounts, sign-in, two-factor authentication, registration and system email, one folder per feature, in four groups:

- **Signing in.** `auth/`, `password-reset/`.
- **A member's own security.** `security/` puts the Security page together from `email-verification/`, `totp/` and `sessions/`.
- **This amplop.** `members/`, `registration/`, `system-email/`: the settings only administrators have.
  `registration/` also holds the visitor's `/register` and `/register/complete` pages.
- **First setup.** `setup/`, and `setup-reminder/`, the banners for each setup step the signed-in member owes.
