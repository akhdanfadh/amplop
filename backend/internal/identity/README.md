# Identity

The identity area holds the accounts of an amplop instance and everything that decides who a request comes from: signing in, two-factor authentication, the first administrator, registration, maintenance, and the email amplop itself sends.
Every other area learns the signed-in member from its access check.

## Features

- `account`: an account's email, password and role, and the one place a password is checked.
- `members`: an administrator's list of accounts, and deactivating or reactivating one.
- `setup`: the first administrator, made once with the setup token.
- [`recovery`](recovery/README.md): an administrator's password replaced from the host, and the notice that tells every administrator.
- [`session`](session/README.md): signing in, with a password and then a code, and the sessions a member holds.
- [`totp`](totp/README.md): two-factor authentication with an authenticator app and backup codes.
- `registration`: whether new members may register, and the link that lets one in.
- `maintenance`: whether amplop is under maintenance, so that only administrators can use it, its start and end, and the choice of what the end after a restore does with members' passwords.
- `emailverification`: the link that proves a member reads their email address.
- [`passwordreset`](passwordreset/README.md): the link that lets a member choose a new password, and the notice afterwards.
- `restorenotice`: the email and the notice that tell each member amplop was restored from a backup, the notice's dismissal, and the list of those not emailed.
- [`systememail`](systememail/README.md): the mail server settings an administrator saves, every message amplop sends through them, and the notice that tells every administrator of a change.

Around them, `identityapi` holds the operations, `identityjobs` the background jobs, `identitystore` the PostgreSQL code, `identitycli` the console of `recover-admin`, and `systememail/smtp` the connector to a mail server.
[Package layout](../../README.md#package-layout) says what each is for, and [`.go-arch-lint.yml`](../../.go-arch-lint.yml) what it may import.

## Which feature uses which

```mermaid
flowchart TD
    Setup["setup"] --> Sessions["session"]
    Sessions --> Accounts["account"]
    Sessions --> TwoFactor["totp"]
    Verification["emailverification"] --> Mail["systememail"]
    Registration["registration"] --> Mail
    Reset["passwordreset"] --> Mail
    Registration --> Maintenance["maintenance"]
    Reset --> Maintenance
    Recovery["recovery"] --> Mail
    Members["members"]
    RestoreNotice["restorenotice"] --> Mail
```

An arrow is a call from one feature's service to another's.
The five arrows to `systememail` are sends.
No feature calls `members`, `setup`, `recovery`, `registration`, `emailverification`, `passwordreset`, or `restorenotice`.

A feature also uses another's types and plain functions with no service call, which no arrow shows, e.g. `account`'s password rule or `maintenance`'s rule on whom it keeps out, and reaches another's tables for a read, e.g. `session` the row that says whether amplop is under maintenance.
Only writes have one owner ([Queries](../../README.md#queries)).

## How the area is built

`identity.New` does no I/O (its comment says what that covers), whatever the role and the settings.
So `amplop export-openapi` builds the area with no database behind it, and a role that mounts one half builds the other at no cost.
`identityapi.Register` and `identityjobs.Register` take each service they use as an argument of its own type.
A service that `New` forgets or swaps then fails the build, where a struct of services would compile with a field left empty and a job silently left out.
`identity.RecoverAdmin` builds `recovery` alone, so the command works when another setting is wrong ([`recovery`'s README](recovery/README.md)).
`identity.StartMaintenance` and `identity.EndMaintenance` build `maintenance` alone in the same way.

## Writes that span features

A write that changes another feature's tables, or more than one feature's, is one method of `identitystore.DB` in one transaction:

- `UpdateSetup` and `CompleteRegistration`: `account`'s new administrator, or new member.
- `RedeemEmailVerification`: `account`'s verified time.
- `CompleteSignIn`: `session`'s challenge and session, the code or backup code `totp` then counts as used, and `totp`'s counted attempt, which it clears.
- `FinishTOTP`: `totp`'s factor and backup codes, and `session`'s sessions, which it replaces.
- `DisableTOTP`: `totp`'s factor, backup codes, and attempt, and `account`'s stopped two-factor offer, which it clears.
- `StopTOTPOffer`: `account`'s stopped two-factor offer.
- `UpdateMember`: `account`'s deactivation, and with it `session`'s sessions and unfinished sign-ins and the links of `emailverification` and `passwordreset`.
- `CompletePasswordReset`: `passwordreset`'s links, `account`'s password and stopped two-factor offer, `session`'s sessions, sign-ins, and attempts, `totp`'s unfinished setup and waiting backup codes, and the notice's job.
- `UpdateMaintenance`: the maintenance row, and with it, when a restore's maintenance ends, the expiry of `account`'s passwords where it stops them, and `restorenotice`'s emails to those not emailed yet.
- `UpdateRecovery`: `account`'s password and stopped two-factor offer, `totp`'s factor and attempts, `session`'s sessions, sign-ins, and attempts, `passwordreset`'s links, and `recovery`'s job; with the option `--remove-system-email` also `systememail`'s settings and counted test messages, and every account's links.

Each takes its locks in the order the package comment of `internal/infra/postgres` gives.

The rows a recorded restore changes are saved in the database kit's transaction that ends the restore, not in one of `identitystore.DB`: `account`'s passwords (`ExpireAdminUserPasswordsWithoutTOTP`), the maintenance row (`StartMaintenanceAfterRestore`), and `restorenotice`'s row for every account, with an email to each administrator (`SaveRestoreNotices`), in the order `identity.RestoreSteps` gives.

## Decisions across features

**A signed-in operation that lets someone in who could not get in before, or takes away the access of someone else who has it, asks for the account's password.**
"Someone else" is another person than the one whose account asks, and "access" is signing in and using the account: ending a session alone takes none, and who has no account has none to lose.
The password is in the same request, as `currentPassword`, and the handler checks it first, with `verifyPasswordProof`; a wrong one counts as a wrong sign-in.
`TestPasswordProof` makes every administrator's operation that writes say whether it asks.
Whoever has only a session, e.g. at an unlocked computer, must then also know the password ([OWASP, "Require Re-authentication for Sensitive Features"](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html#require-re-authentication-for-sensitive-features)).
Starting maintenance asks, since it takes away every member's access.
Every end asks too, also of one started by hand: else whoever has only a session could undo the start.
Closing registration asks nothing: nobody who has an account loses access.
Nor does the choice of what the end of a restore's maintenance does with members' passwords: only the end carries it out, and that asks.
Neither does the test message of system email, though a passed test ends a pause of registration: it brings back only what an administrator opened.
The password is enough also with two-factor authentication: the session already proved the code ([NIST SP 800-63B-4, "Reauthentication"](https://pages.nist.gov/800-63-4/sp800-63b.html#aal2reauth), which assumes shorter sessions).
Two-factor setup asks the same way before it shows a secret.
Not built: one prompt that opens such operations for some minutes, since whoever is at the browser meanwhile passes too.

**A member's ID is made from a number only at the edges.**
A feature takes a member as a `memberid.ID` and never makes one, so only the members handlers, which administrators alone reach, can act for a member a request names.
A lint rule says where one may be made ([`.golangci.yml`](../../.golangci.yml), the `memberid.From` entry).
The area keeps no list of methods a handler must not call.
Where a number from a request could do harm, the method takes a type that only the code that issued the number makes, e.g. `session.ReservedAttempt`.
What a handler may hand a method such as `systememail.Service.Send` is left to review.

**Maintenance is one state, whatever started it.**
An administrator starts it in the app, the operator with `amplop start-maintenance`, and a recorded restore by itself: `identity.RestoreSteps` starts it in the transaction that ends the restore, so no copy serves the restored database before members are kept out.
It keeps out the same people each time.
Its reason, saved with it, chooses the words and the page an administrator ends it on, what the end does with passwords, and whom amplop emails about a restore, and when.
The end after a restore expires every member's, since the backup may hold one that someone replaced, unless an administrator saved the choice to keep them.
A member whose password expires needs the emailed link to get in, so an end that expires them is refused until a test message has passed since the restore, unless no member is active (`allowedActions` in `maintenance`).
The restore itself stops the password of an administrator without two-factor authentication, who could else sign in with it during maintenance.
Each feature refuses for itself: `session` a member, at sign-in and at every request, `registration` every visitor, and `passwordreset` everyone, administrators included.
A member's session from before stays and may only be asked about and signed out of ([`session`'s README](session/README.md)), so the member's open pages go on once maintenance ends.
`session`, `registration`, and `passwordreset` read the state without its lock (`maintenance.Service.CheckEnded` says why).

**Every limit on attempts over a period counts the same way.**
Sign-in, setup, two-factor codes, registration, verification links, password reset links, and test messages of system email each count their attempts with `attemptlimit.Wait`.
Each saves them in the database kit's table `transient.attempts` ([`attemptstore`](../infra/postgres/attemptstore/attemptstore.go)).
Those that count per client (sign-in and setup, password reset) name the client by `clientprefix`.
The package comments of both say why, and [Adding a limit](../../README.md#adding-a-limit) says what a new one needs.
An unfinished sign-in is also ended, after `challengeFailureLimit` wrong codes ([`session/challenge.go`](session/challenge.go)).

**Elsewhere.**
[`session`'s README](session/README.md) says how a sign-in runs and why the code step is sign-in's.
[`systememail`'s README](systememail/README.md) says why the settings are a row and not environment variables, and how a failed send is logged.
[`recovery`'s README](recovery/README.md) says why recovery has two types and what its notice is for.
[Adding a background job](../../README.md#adding-a-background-job) says what a job's input may hold and why its steps read the rest.
