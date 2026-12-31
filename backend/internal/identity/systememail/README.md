# System email

Package `systememail` sends amplop's own messages: test messages, links, and notices.
This file covers what spans more than one file.
Each file's comments cover the rest.

## Why there are no environment variables

The settings are one database row that an administrator edits on the Settings page.
Three rules need them there.
Registration opens only once the saved settings have passed a test message (`registration.tested`), and every save clears that pass.
Every save is also recorded in the audit log with the administrator who made it.
Their removal, by `amplop recover-admin --remove-system-email` ([`recovery`](../recovery/README.md#decisions)), is recorded too, with no actor.
Administrators are told of a save that replaced settings, by email and in the app, with who made it and when.
A change to an environment variable would skip all three.

## Why a save has no limit of its own

[`testmessage.go`](testmessage.go) limits test messages, and says why.
A save has no such limit: it asks for the account's password, whose wrong tries the sign-in limits count, and a save that replaced settings tells every administrator.
A limit there would refuse an administrator who puts earlier settings back.

## Where it may connect

An administrator types the mail server's address, so `server` hands the sender the floor rule of [`infra/outbound`](../../infra/outbound/outbound.go), whose package comment says what that allows.
Saving the settings does not ask the rule: a refused address fails the send at `connect`.

## How a failed send is logged

A failed send logs one warning, after the guard's own when the address was refused.
On its way there, the reply the mail server wrote passes through three files, each removing what must not reach the log.

```mermaid
sequenceDiagram
    participant Feature as Feature, e.g. registration
    participant Service as systememail.Service
    participant SMTP as smtp.Sender
    participant Server as Mail server
    Feature->>Service: Send(outgoing)
    Service->>SMTP: Send(server, password, message)
    SMTP->>Server: sign in, sender, recipient, message
    Server-->>SMTP: refusal
    Note over SMTP: a sign-in reply keeps only its codes (signin.go)
    Note over SMTP: a later reply loses credentials and recipient (redaction.go)
    SMTP-->>Service: SendError with the step and the cleaned reply
    Note over Service: a private message's SendError loses the reply (send.go)
    Service->>Service: log the warning
    Service-->>Feature: SendError
```

- [`smtp/signin.go`](smtp/signin.go): what a failed sign-in keeps of the reply.
- [`smtp/redaction.go`](smtp/redaction.go): what a later reply loses.
- [`send.go`](send.go): what the warning holds, and when the returned error, and with it the warning, leaves out the reply ([`Outgoing.Private`](send.go)).
- [`sender.go`](sender.go): when a send is unconfirmed (`unconfirmed=true` in the warning) and when a refusal is permanent ([`SendError`](sender.go)).

A failed sign-in logs, for example:

```text
time=2026-11-01T10:00:00.000Z level=WARN msg="system email send failed" purpose="test message" reason=auth host=smtp.example.com port=587 security=starttls username=amplop@example.com code="535 5.7.8" err="SMTP error 535: 5.7.8" request_id=0b9d6a56-3f4e-4c1a-9d2b-7e8f0a1b2c3d
```

## How a change is told

A save over saved settings emails every active administrator, through the settings it replaced; [`changenotice.go`](changenotice.go) says why through those.
The app shows it to them too: the settings' answer says until when (`ChangeShownUntil`), and the web app's `SystemEmailChanged` draws the banner from that.

```mermaid
sequenceDiagram
    participant API as identityapi
    participant Store as identitystore
    participant Worker as identityjobs worker
    participant Service as systememail.Service
    participant Old as The replaced mail server
    API->>Store: UpdateSystemEmail, through Service.Save
    Note over Store: one transaction, a copy of the settings in force, the new settings, the audit event, and the saved job
    Store-->>API: saved, and no mail server was asked
    Worker->>Service: Administrators
    loop each active administrator
        Worker->>Service: SendChangeNotice
        Service->>Store: ReadSystemEmailChangeNotice, the copy and the addresses
        Service->>Old: the email, with the copy's server and password
    end
    Worker->>Service: DiscardReplacement, also after a send gave up
```

- [`identitystore/systememail.go`](../identitystore/systememail.go): what the save's transaction writes; [the migration](../../infra/postgres/migrations/00011_create_system_email_replacements.sql): the copies' table.
- [`identityjobs/systememail_changenotice.go`](../identityjobs/systememail_changenotice.go): the workflow; [`identityjobs/administrators.go`](../identityjobs/administrators.go): the order of its sends; [`identityjobs/waits.go`](../identityjobs/waits.go): its retries.
- [`changenotice.go`](changenotice.go): what the email says.
- [`docker/README.md`](../../../../docker/README.md#when-system-email-changes): what an administrator does when nobody they trust made the change.

The rejected choices for the copy:

- Columns on the settings' own row: they hold one copy, and [the migration](../../infra/postgres/migrations/00011_create_system_email_replacements.sql) says why each save needs its own.
- Several rows in the settings' own table, one marked as in use: a query that forgets the mark would send reset links through an old server.
- The settings in the job's input: the migration says what the input holds instead.
- Who saved and when in the copy's row: the job's input holds both, and nothing reads them from the row.
- One copy for each administrator: the sealed password would be stored once for each of them.
- A copy that goes at a set time: it would keep the password when nothing needs it, or go while its email still waits.

The job stops at a refused sign-in and at any refusal for good, for the reasons in [`outcome.go`](outcome.go), unlike the other notices, whose retries leave an administrator time to fix the settings.
Rejected: trying for a day, which would keep the sealed password and need its key for that long, while what still fails when the retries end, with settings nobody can change, mostly fails for good.

An unverified administrator is emailed too: the one that setup makes is unverified at first, and would otherwise not be warned at all.

## How a send ends

How a send ends for a job, which failures are final and which are tried again, is in [`outcome.go`](outcome.go).
