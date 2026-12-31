# Identity

Accounts, sign-in, two-factor authentication, registration, maintenance, and system email, one folder per feature, or per piece that several features share, in five groups:

- **Signing in.** `auth/`, `password-reset/`.
  `password-from-link/` holds the page of an emailed link that sets a password, which `password-reset/` and `registration/` share: each brings its own operation, schema, and words.
  `ask-for-link/` holds the form that asks for an emailed link, and the state of the page around it (`AskForLinkShown`), which the same two share: each page brings its own operation, schema, and words.
  Each has a folder of its own, since neither feature owns it.
- **A member's own security.** `security/` puts the Security page together from `email-verification/`, `totp/`, `sessions/`, and, once a restore's notice is dismissed, `restore-notice/`.
  `password-proof/` asks a signed-in member for their password again, on a page (`PasswordForm`, as in `totp/`) or in a dialog over one (`PasswordDialog`, as in `system-email/`): each caller brings its own operation and words.
- **This amplop.** `members/`, `registration/`, `maintenance/`, `system-email/`: the settings only administrators have.
  On `restore-notice/`'s page (below) an administrator checks this amplop after a restore from a backup, and chooses what the end of its maintenance does with members' passwords (`PasswordsSection`).
  A restore's maintenance ends only there, under those checks (`EndSection`), and one started by hand only on Maintenance (`MaintenanceSection`), so each has one button; `MaintenanceBanner` leads to the right one.
  `maintenance/` also holds the card a kept-out member meets (`MaintenanceCard`).
  `registration/` also holds the visitor's `/register` and `/register/complete` pages, and `system-email/` the banner that tells every administrator of a change (`SystemEmailChanged`).
  The page of `system-email/` also says how many amplop has not emailed about a restore, with a link to the page that lists them (`RestoreEmailsReminder`, from `restore-notice/`).
- **After a restore.** `restore-notice/` tells every member whose account was in the backup: a banner (`RestoreNoticeBanner`) leads to the page that says what to check (`RestoreNoticePage`), where they dismiss it, and Security then keeps the way back (`RestoreNoticeSection`).
  All three read the notice from the session.
  On that page an administrator also sees whom amplop has not emailed about the restore, and emails them (`RestoreEmailsSection`).
  The two-factor offer (`TwoFactorSetupPage`) reads it too, to say why it might be back.
- **First setup.** `setup/`, and `setup-reminder/`, the banners for each setup step the signed-in member owes.

## The two-factor offer

`/two-factor-setup` offers two-factor authentication to an account that has none and has not said "Don't ask again", between signing in and the page the sign-in was for, which its address carries (`offerSearch`).
Two ways lead there: a sign-in that the password alone completed (`SignInPage`), and `/setup`, whose form (`SetupForm`) creates the first administrator, whom the server signs in, and which `SetupGate` then leaves for the offer, where `SetupDoneNotice` shows.
The offer holds nobody: `_app` knows nothing of it, so someone who leaves it, e.g. by the address bar, is in the app, and meets it again at the next sign-in.

## Kept on purpose

- `SetupGate` is a component, not a guard in the routes: with guards the first two reads ran one after the other, "Loading..." flashed on a fast load, and a mistyped address on a fresh server showed "Page not found" (tried for [#50](https://github.com/akhdanfadh/amplop/issues/50)).
- Two-factor setup takes its step from the server's status, so its page and its card (`TwoFactorSetupPage`) hold no order of their own.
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
