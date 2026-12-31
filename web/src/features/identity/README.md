# Identity

Accounts, sign-in, two-factor authentication, registration, maintenance, and system email, one folder per feature, or per piece that several features share, in four groups:

- **Signing in.** `auth/`, `password-reset/`.
  `password-from-link/` holds the page of an emailed link that sets a password, which `password-reset/` and `registration/` share: each brings its own operation, schema, and words.
  `ask-for-link/` holds the form that asks for an emailed link, and the state of the page around it (`AskForLinkShown`), which the same two share: each page brings its own operation, schema, and words.
  Each has a folder of its own, since neither feature owns it.
- **A member's own security.** `security/` puts the Security page together from `email-verification/`, `totp/` and `sessions/`.
  `password-proof/` holds the form that asks a signed-in member for their password again (`PasswordForm`), and that form in a dialog over the page (`PasswordDialog`): each step that asks, e.g. `totp/`'s, brings its own operation and words.
- **This amplop.** `members/`, `registration/`, `system-email/`: the settings only administrators have.
  `restore-notice/` is the page that says what to check after a restore from a backup, and `maintenance/` its section that ends maintenance; `MaintenanceBanner` leads there.
  `registration/` also holds the visitor's `/register` and `/register/complete` pages, and `system-email/` the banner that tells every administrator of a change (`SystemEmailChanged`).
- **First setup.** `setup/`, and `setup-reminder/`, the banners for each setup step the signed-in member owes.

## The first administrator

`/setup`'s form (`SetupForm`) creates the first administrator, and the server signs them in as an administrator.
`SetupGate` then leaves `/setup` for `/`, and `_app`'s guard sends an administrator without two-factor authentication on to `/two-factor-setup`, where `SetupDoneNotice` shows.
The server refuses them nothing, and that guard goes with [#293](https://github.com/akhdanfadh/amplop/issues/293)'s second part.

## Kept on purpose

- `SetupGate` is a component, not a guard in the routes: with guards the first two reads ran one after the other, "Loading..." flashed on a fast load, and a mistyped address on a fresh server showed "Page not found" (tried for [#50](https://github.com/akhdanfadh/amplop/issues/50)).
- Two-factor setup takes its step from the server's status, so its page and its card (`TwoFactorSetupPage`) hold no order of their own; why the card leaves only once is beside `exit` there.
- Three more are not identity's own: why the session is read three ways is in `../../../README.md`, "Routes"; why the theme is amplop's own code is beside `themeScript`; and why a request's deadline has its own timer is beside it in `../../api/transport.ts`.

## Left for later

A 403 on an administrator's page is an ordinary failure: no administrator loses the role while signed in today.
A feature that adds a way to lose it, e.g. a role change, decides what an open page does then.

## Known limits

- With no connection, the look at the session after a lost sign-in (`signedInAs`) gets no answer either, and where only the sign-in's answer was lost, its cookie with it, the look finds nobody signed in: either way the form asks for another try.
  The same holds while amplop starts or updates, when the look gives up as the page says so.
  If the first try had worked, that one leaves a second session under "Signed-in browsers" until it expires.
  Reopened by a member who found one there and took it for a stranger's.
- A member who signs in again over their own session gets their mail on the session of before (`signedInAs`) when no answer comes, or a server's failure, and the sign-in did not complete, e.g. for a wrong password.
  A sign-in that still arrives ends that session, and the member's next request opens sign-in.
  Reopened by a member who was sent to sign-in that way.
- A bookmark of the form that a pressed way to sign in opened (`signInAsked`) opens the form again, not the mail, also for a member who is signed in.
  Reopened by a member who signs in each time for that reason.
- `/verify-email` forgets that it verified an address on a reload, and on Back: it then says how to get a link, and that a verified address needs none.
  Reopened by a member who asked for a new link after that.
