# Mail providers

A mail provider is a service that keeps a member's mailbox, e.g. Gmail.
In this folder, a connector is the one package that talks to one mail provider: `google` talks to Gmail and to Google's sign-in.
Each mail feature that calls a provider declares one exported `Connector` interface in its `connector.go` and holds the connector it is given as `connector`; in a feature's code, `provider` is this folder's package.
`mail.New` hands the connector to each feature, so the build fails where a connector stops fitting.
The rest of the backend also calls amplop's packages for its other outside systems connectors; their interfaces are named for what they keep or do, e.g. `messagecontent.Store` for the content folder.
So in a mail feature `Connector` always means the mail provider's.

```mermaid
flowchart LR
    Accounts["connectedaccount"] --> Google["provider/google"]
    Sync["mailsync"] --> Google
    Content["messagecontent"] --> Google
    Conversations["conversation"] --> Google
    Labels["label"] --> Google
    Outgoing["outgoingmessage"] --> Google
    Google --> Gmail["Gmail and Google sign-in"]
```

## What holds for every connector

Every call to a saved account's mailbox takes its `connectedaccount.AccessToken`, which `connectedaccount.Service.Token` hands out after it checked that the account may still be used.
The one call before an account is saved, the connect flow's profile read, takes the grant's own access token, which no `Token` checked.
A connector reports a token the provider refused by calling the token's `Refused`, so the next `Token` trades the refresh token again; a token no `Token` handed out reports to no one.
`google` does it in one place, the transport of its Gmail client.
The connector's error then wraps [`provider.ErrAccessTokenRefused`](provider.go), which `google` also adds in one place, `redactGmail`.
A job takes a new token when it next runs the step, or in its next run.
A member's request has no next try, so `messagecontent`, `label` and `conversation` ask [`connectedaccount.Service.AfterRefusal`](../connectedaccount/access.go) once.
They answer with the account's state, or, when the provider handed out another token, that trying again may work.
A refusal that is not the answer is not asked about: the list of labels after a change that already failed, and the rest of a conversation change the provider made in part.
Nor is the list of mailboxes a conversation action may need for its write, nor a thread's refusal once that action's budget is over ([An action's path](../conversation/README.md#an-actions-path)).

A call that goes through `google`'s `retry`, i.e. the sync and content calls, a label's edit and delete, and a conversation's change, waits and tries again while Gmail is busy (a rate limit, a server error or a timeout), and ends in [`provider.ErrBusy`](provider.go) when the tries run out, or at once when waiting there cannot help, e.g. when the Google project's daily quota is used up.
These return the provider's error at once: the call that creates a label (Gmail may have made it before failing; the label list read before it is retried), the send's calls (the send, the sending mailbox's address, and the check after an unanswered send), the connect flow's profile read, and the OAuth calls (the code exchange, a refresh, a revoke).

An error from a connector carries the provider's status and its reason or error code (Gmail's `reason`, or OAuth's `error`), never a token or the text of the provider's answer, also when the answer can't be read, since errors are logged.

The provider's own IDs are words the features share: the message and thread IDs that `mailsync` saves are what `conversation`, `label`, `messagecontent` and `outgoingmessage` give back to the provider.

A label change, opening a message and a conversation action or change give the way to the provider's answer a limited time, the provider budget (`WithBudget` in [`budget.go`](budget.go)); fetching one part of a message, e.g. an attachment, takes none ([Accepted gaps](../messagecontent/README.md#accepted-gaps)).
When it runs out, the step that was running says whose it was.
`label` and `messagecontent` report a connector's call as [`provider.ErrBusy`](provider.go) (`BusyIfSpent`), and `conversation` takes its connector's error as it is; `connectedaccount.Service.Token` reports its trade at the provider as `connectedaccount.ErrRefreshFailed` and every other step of its own as `provider.ErrOwnStepOutOfTime` (`OwnStepOutOfTimeIfSpent`).
`mailapi` answers the provider's two as 503 `mail-provider-busy` and amplop's own as 503 `service-busy`; a conversation action or change has one reason for both sides, `failed`.

## One interface for everything, rejected

One interface in this folder that every feature takes would list in one place what a connector must do.
It cannot compile: the connector returns the features' own types, e.g. `mailsync.MessagePage`, so this folder would import the features while the features import it, and Go refuses an import cycle ([Import declarations](https://go.dev/ref/spec#Import_declarations)).
An interface that no feature imports compiles, but then nothing uses it.
What a connector implements is each feature's interface:

- [`connectedaccount`](../connectedaccount/connector.go)
- [`conversation`](../conversation/connector.go)
- [`label`](../label/connector.go)
- [`mailsync`](../mailsync/connector.go)
- [`messagecontent`](../messagecontent/connector.go)
- [`outgoingmessage`](../outgoingmessage/connector.go)
