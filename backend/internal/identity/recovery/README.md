# Administrator recovery

Package `recovery` lets the host operator restore an administrator who lost their password, authenticator, and backup codes, and tells every administrator that it happened.
This file covers what spans more than one file.
Each file's comments cover the rest.
The operator's steps are in [`docker/README.md`](../../../../docker/README.md#administrator-recovery).

## Why two types

Recovery runs in two programs.
[`Command`](command.go) runs in `amplop recover-admin`, which reads only the database settings.
It has no encryption keys, so it cannot read the saved SMTP password, and no mail server.
[`Service`](notice.go) runs in the worker, which has both, and sends the emails.
One type would make the command load keys it does not need.

## How the notice travels

```mermaid
sequenceDiagram
    participant Command as recovery.Command
    participant Store as identitystore
    participant Worker as identityjobs worker
    participant Service as recovery.Service
    participant Mail as systememail.Service
    Command->>Store: UpdateRecovery
    Note over Store: one transaction: the password, the cleared sign-ins, the audit event and the saved notice
    Store-->>Command: committed
    Note over Worker: DBOS starts the saved run from its own tables
    Worker->>Service: Administrators
    Service-->>Worker: active administrator IDs
    Note over Worker: DBOS records the list
    loop each administrator, the recovered one first
        Worker->>Service: Send
        Service->>Store: ReadRecoveryNotice
        Service->>Mail: Send
        Mail-->>Service: sent, or why not
        Service-->>Worker: outcome, or an error to retry
        Note over Worker: DBOS records the finished send
    end
```

- [`identitystore/recovery.go`](../identitystore/recovery.go): what the transaction changes.
- [`identityjobs/recovery_notice.go`](../identityjobs/recovery_notice.go): the workflow; [`identityjobs/administrators.go`](../identityjobs/administrators.go): its order; [`identityjobs/waits.go`](../identityjobs/waits.go): its retries.
- [`notice.go`](notice.go): what one send reads and writes, and to whom it does not send; [`systememail/outcome.go`](../systememail/outcome.go): how a send ends.

## Decisions

The notice is saved in the recovery's own transaction.
A recovery that fails saves no notice, and one that succeeds always has one.
The rejected choice was to send from the command after it commits: a crash between the two would leave a recovery nobody hears of.
A worker that is down sends the saved notice once it starts.

The worker lists the administrators once, then sends to each in its own step.
The rejected choice was one step that sends to everyone, which a retry would repeat for every administrator.

The notice catches a careless recovery, not a careful attacker.
Whoever can run recovery can also write to the database, and so delete the saved notice, stop the worker, or clear the settings' test.
