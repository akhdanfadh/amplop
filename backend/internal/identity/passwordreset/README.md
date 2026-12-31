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
    Note over Service: refused for every email while amplop is under maintenance
    Service->>Store: RecordPasswordResetRequest
    Note over Store: one transaction: the client's limit, the attempt and the saved link job
    API-->>Visitor: requested, the same for every email
    Worker->>Service: LinkTry
    Service->>Store: CreatePasswordResetLink
    Note over Store: one transaction: the account's lock and limits, the link and its count
    loop each try, the same link while it works
        Service->>Store: ReadPasswordReset, from the second try on
        Service->>Mail: Send the link
    end
    Visitor->>API: the link's secret, the email and a new password
    API->>Service: Complete
    Service->>Store: ReadPasswordReset
    Note over Service: hash the password
    Service->>Store: CompletePasswordReset
    Note over Store: one transaction: the account's lock, the password, the ended sign-ins and unfinished two-factor changes, the two-factor offer started again, the deleted links and the saved notice job
    API-->>Visitor: the account's email, to sign in with
    Worker->>Service: SendNotice
    Service->>Store: ReadPasswordChangedNotice
    Service->>Mail: Send the notice
```

- [`request.go`](request.go), [`link.go`](link.go), [`complete.go`](complete.go), [`notice.go`](notice.go) and [`cleanup.go`](cleanup.go): the rules of each step; [`outcome.go`](outcome.go): how a job ends.
- [`identityapi/passwordreset.go`](../identityapi/passwordreset.go): the two operations.
- [`identitystore/passwordreset.go`](../identitystore/passwordreset.go): what each transaction locks and changes.
- [`identityjobs/passwordreset_link.go`](../identityjobs/passwordreset_link.go) and [`identityjobs/passwordreset_changednotice.go`](../identityjobs/passwordreset_changednotice.go): the two workflows; [`identityjobs/waits.go`](../identityjobs/waits.go): their retries; [`identityjobs/passwordreset.go`](../identityjobs/passwordreset.go): the links' cleanup.

## Decisions

One request saves one link and counts once toward the account's limits, however many tries its send takes.
Two cases save and count a second one: a worker that stops before the job has recorded its send, and a save that committed while its answer was lost.
A send that was not confirmed may still have arrived, so a failed one keeps its link and its count.
The rejected choices:

- A new link for each try: one request in a mail server's outage used up the account's links for the hour, and a send that had arrived unconfirmed was followed by a second working link.
- The secret as a saved step result, so that DBOS could retry the send alone: DBOS's tables would hold a live link.

The two jobs do not retry the same failures.
Both stop when retrying cannot help, e.g. at a recipient the mail server refuses for good.
The link job also stops at a refused sign-in and at any other refusal for good ([`systememail/outcome.go`](../systememail/outcome.go)): any visitor's request for a known email starts one, so its retries would repeat a refused sign-in as often as people ask, and the member can ask again.
The notice job retries those ([`systememail/outcome.go`](../systememail/outcome.go)): no one can ask for a lost notice again, its retries leave an administrator time to fix the settings, and only a completed reset starts one.
The rejected choices:

- One rule for both jobs: either a notice is lost at its first refusal, or the link job repeats refused sign-ins.
- The link job stopping only at a permanent refusal: a mail provider that throttles sign-ins answers with a temporary one.
- No retries in the link job: a restart of the mail server would lose the link, and the member is never told that a send failed.

An email without an account is neither kept nor logged: a request's attempt holds the client, and a link's attempt holds the account, and the job's input and log lines hold only the account's ID.
No row or log line names both.
While a request's attempt is kept, someone who can read the database can still match it with the job saved in the same transaction; after that, nothing saved tells who asked.
The member's own limits are what protects their inbox.
A saved link's row holds its account's own address, until the link is deleted.

Three writers delete an account's reset links, each in its own transaction: a completed reset, a deactivation ([`identitystore/members.go`](../identitystore/members.go)) and `amplop recover-admin` ([`identitystore/recovery.go`](../identitystore/recovery.go)).
With `--remove-system-email` the last deletes every account's, since whoever saved the settings may hold a link for each.
The link job checks its link before each later try ([`link.go`](link.go)), and mails nothing once the link no longer works.
