# System email

Package `systememail` sends amplop's own messages: test messages, links, and notices.
This file covers what spans more than one file.
Each file's comments cover the rest.

## Why there are no environment variables

The settings are one database row that an administrator edits on the Settings page.
Two rules need them there.
Registration opens only once the saved settings have passed a test message (`registration.tested`), and every save clears that pass.
Every save is also recorded in the audit log with the administrator who made it.
Their removal, by `amplop recover-admin --remove-system-email` ([`recovery`](../recovery/README.md#decisions)), is recorded too, with no actor.
A change to an environment variable would skip both.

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

How a send ends for a job, which failures are final and which are tried again, is in [`outcome.go`](outcome.go).
