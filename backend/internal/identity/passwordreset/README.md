# Password reset

Package `passwordreset` lets a user who forgot their password choose a new one through a link sent to their verified email.
This file covers what spans more than one file.
Each file's comments cover the rest, and the API's descriptions the answers and limits a client meets.

## How a reset travels

The API answers, and the worker sends both emails.

```mermaid
sequenceDiagram
    participant Visitor
    participant API as identityapi
    participant Service as passwordreset.Service
    participant Store as identitystore
    participant Worker as identityjobs worker
    participant Mail as systememail.Service
    Visitor->>API: ask for a link, with an email
    API->>Service: Request
    Service->>Store: RecordPasswordResetRequest
    Note over Store: one transaction: the client's limit, the attempt and the saved link job
    API-->>Visitor: requested, the same for every email
    Worker->>Service: SendLink
    Service->>Store: CreatePasswordResetLink
    Note over Store: one transaction: the account's lock and limits, the link and its count
    Service->>Mail: Send the link
    Visitor->>API: the link's secret, the email and a new password
    API->>Service: Complete
    Service->>Store: ReadPasswordReset
    Note over Service: hash the password
    Service->>Store: CompletePasswordReset
    Note over Store: one transaction: the account's lock, the password, the ended sign-ins, the deleted links and the saved notice job
    API-->>Visitor: the account's email, to sign in with
    Worker->>Service: SendNotice
    Service->>Store: ReadPasswordChangedNotice
    Service->>Mail: Send the notice
```

- [`request.go`](request.go), [`link.go`](link.go), [`complete.go`](complete.go), [`notice.go`](notice.go) and [`cleanup.go`](cleanup.go): the rules of each step; [`outcome.go`](outcome.go): how a send ends.
- [`identityapi/passwordreset.go`](../identityapi/passwordreset.go): the two operations.
- [`identitystore/passwordreset.go`](../identitystore/passwordreset.go): what each transaction locks and changes.
- [`identityjobs/passwordreset_link.go`](../identityjobs/passwordreset_link.go) and [`identityjobs/passwordreset_changednotice.go`](../identityjobs/passwordreset_changednotice.go): the two workflows; [`identityjobs/waits.go`](../identityjobs/waits.go): their retries; [`identityjobs/passwordreset.go`](../identityjobs/passwordreset.go): the cleanups' schedules.

## Decisions

Each try of the link job saves a link of its own, and each counts toward the account's limits.
A retry cannot mail the earlier try's link: its secret would have to be a saved step result, and DBOS's tables would then hold a live link.
The rejected choice was to leave a retry's link out of the count: a send that was not confirmed may still have arrived, so the inbox could get more links than the limits allow.

An email without an account is neither kept nor logged: the attempt's row holds the client, and the account once it got a link, and the job's input and log lines hold IDs.
A saved link's row holds its account's own address, until the link is deleted.

Three writers delete an account's reset links, each in its own transaction: a completed reset, a deactivation ([`identitystore/members.go`](../identitystore/members.go)) and `amplop recover-admin` ([`identitystore/recovery.go`](../identitystore/recovery.go)).
