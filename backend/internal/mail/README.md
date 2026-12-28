# Mail

The mail area connects members' mailboxes at a mail provider, keeps a copy of their mail, shows it, changes it and sends from it.
Every request works on the mail of one member, the signed-in one.

## Features

- `connectedaccount`: the accounts members connect, and the access token every call to a mailbox takes.
- [`mailsync`](mailsync/README.md): the copy of each account's messages and mailboxes, and in amplop the only writer of it; `amplop-seed` writes made-up mail through the same storage method.
- [`conversation`](conversation/README.md): the list a member reads, derived from that copy, and the changes a member makes to it.
- [`label`](label/README.md): a member's own labels, changed at the provider.
- [`messagecontent`](messagecontent/README.md): what a message holds, its bytes kept in a folder.
- [`outgoingmessage`](outgoingmessage/README.md): the messages members send, and what became of each.
- [`search`](search/README.md): finds a member's messages through an index outside PostgreSQL.

Around them, `mailapi` holds the operations, `mailjobs` the background jobs, `mailstore` the PostgreSQL code, and [`provider`](provider/README.md) the connectors to mail providers.
[Package layout](../../README.md#package-layout) says what each is for, and [`.go-arch-lint.yml`](../../.go-arch-lint.yml) what it may import.

## Which feature uses which

```mermaid
flowchart TD
    Sync["mailsync"] --> Accounts["connectedaccount"]
    Conversations["conversation"] --> Accounts
    Conversations --> Sync
    Labels["label"] --> Accounts
    Labels --> Sync
    Content["messagecontent"] --> Accounts
    Content --> Sync
    Outgoing["outgoingmessage"] --> Accounts
    Search["search"] --> Content
```

An arrow is a call from one feature's service to another's.
The arrows to `connectedaccount` are first of all for the account's access token ([`provider`'s README](provider/README.md) says why every call takes one).
`conversation`, `label` and `messagecontent` each write through `mailsync`; [its README](mailsync/README.md) names the three methods.
`search` asks `messagecontent` for the text of the messages it indexes.
No feature calls `conversation`, `label`, `outgoingmessage` or `search`.

A feature also reaches another's tables with no service call, which no arrow shows, e.g. `search` reads messages, mailboxes and conversations, a reply reads the synchronized message it answers, and a sync write derives conversations inside its own transaction.
Only writes have one owner ([Queries](../../README.md#queries)).

## How the area is built

`mail.New` does no I/O (its comment says what that covers), whatever the role and the settings.
So `amplop export-openapi` builds the area with no database behind it, and a role that mounts one half builds the other at no cost.
`mailapi.Register` and `mailjobs.Register` take each service they use as an argument of its own type.
A service that `New` forgets or swaps then fails the build, where a struct of services would compile with a field left empty.

## Writes that span features

A write that changes more than one feature's tables, or saves another feature's job, is one method of `mailstore.DB` in one transaction:

- `InsertConnectedAccount`: `connectedaccount`'s account, `mailsync`'s state and first job.
- `DeleteConnectedAccount`: `connectedaccount`'s account, by cascade every feature's rows under it, and the jobs of `connectedaccount`, `messagecontent` and `search`.
- `UpdateSyncedMail`: `mailsync`'s messages and mailboxes, `conversation`'s rows, by cascade `messagecontent`'s, and the jobs of `messagecontent` and `search`.
- `UpdateOutgoingMessage`: `outgoingmessage`'s message, and the account's address in `connectedaccount`.
- `SaveMessageParts` and `SavePartBlob`: `messagecontent`'s rows under `mailsync`'s lock, and `search`'s job.

Each takes its locks in the order the package comment of `internal/infra/postgres` gives.

## Decisions across features

**A member's mail stays that member's.**
A handler takes the member from the checked session and passes that member to every service method that reads or changes mail, and the service answers only for what is theirs.
A job's step, and a method only another feature calls, trusts its caller: most take an account's or a message's ID and do not ask whose it is, e.g. `connectedaccount.Service.Token`.
Lint rules hold the handler's half ([`gorules`](../gorules) and [`.golangci.yml`](../../.golangci.yml)), and the comment on `callWithoutMember` in `gorules` says what it does not see.
`TestContractMemberID` holds that no mail operation names a member in its input; its comment says what that leaves to each feature's tests.

**One writer for an account's mail.**
What a provider call changed in an account's messages and mailboxes is written by `mailsync`, whichever feature made the call.
[`mailsync`'s README](mailsync/README.md) says why, and names the one write that skips the account's lock.

**Elsewhere.**
[`provider`'s README](provider/README.md) says what a connector is and what holds for every connector.
[`search`'s README](search/README.md) says why the index may lag behind PostgreSQL and what then decides what a search shows.
[Calling Gmail](../../README.md#calling-gmail) says what each feature does while Gmail is not configured, which `connectedaccount.Service` alone reads from the connector: `Offers` answers it, and `Token` refuses with `ErrNotConfigured`.
