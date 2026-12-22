# Conversations

`conversation` lists, reads, and changes a member's conversations: each account's messages that share the provider's thread, as one row.
The contract's descriptions say what each operation takes, answers, and refuses.
This file holds what no single comment can.

## The words

The API names three things apart.
A *place* is what a list shows: a view, e.g. `inbox`, or a label's ID, wherever either is accepted, e.g. List Conversations' `place` and a change's `add`.
A *label* is a mailbox the member sees as their own, as `mailsync.Mailbox.IsLabel` says: a Gmail label, later an IMAP folder.
The [`label`](../label/README.md) package changes them.
A *mailbox* stays inside amplop: every label or folder the provider has, as `mailsync.Mailbox` and the `mailboxes` table hold them.

## Rows derived in Go

A conversation's row and places are made by one Go function, `Derive`, from its thread's messages.
`mailstore`'s [`deriveConversations`](../mailstore/conversationderive.go) is the only writer of the two tables that keep them, and its `DESIGN:` paragraph says why the rows are derived in Go, inside every write, and not by a database trigger.
The migration `00033_create_conversations.sql` describes the tables.

`Derive`'s comments say which messages a row is made from.
One row per conversation, the same in every place, is what the web app's data layer keeps, so a row's date is its newest visible message's in every place, as in Gmail's conversation view.

A change to how a row is derived leaves existing rows as they were until their thread is written again: nothing derives every thread again.

The tables exist so a list reads one index and never groups messages.
On 20,000 synthetic conversations over three accounts (PostgreSQL 18, 2026-11-11), a page read in about 3 ms, deep pages included, and every unread count in about 11 ms.

## An action's path

An action (`Apply`) and a change (`ApplyChanges`) take the same path, `run`.
The numbered comments in `Apply`, `ApplyChanges`, `run` and `applyAccount` say each step, and `Apply`'s `DESIGN:` paragraph says why amplop writes only what the provider answered.

```mermaid
sequenceDiagram
    participant H as mailapi
    participant C as conversation Service
    participant A as connectedaccount Service
    participant G as Gmail
    participant S as mailsync Service
    participant D as mailstore
    H->>C: Apply or ApplyChanges
    C->>A: Offers
    C->>D: ListThreads, and ListPlaceMailboxes for a change
    C->>D: ReadConversations, the rows before
    loop each account, at once
        Note over C,G: within the budget
        C->>A: Token
        C->>G: Version
        opt Gmail refused the token, and the account's step ends
            C->>A: AfterRefusal, once, within the budget
        end
        C->>G: ChangeThread or ModifyThread, actionConcurrency at a time
        Note over C,D: on the request's own time, past the budget
        C->>S: UpdateMessages, with the token
        S->>D: UpdateSyncedMail, under the sync state lock
        opt a message is in a mailbox amplop has not listed
            S->>G: Mailboxes, with the same token
            S->>D: UpdateSyncedMail with the list, leaving out what is still unknown
        end
        opt Gmail refused the token for a thread's change
            C->>A: AfterRefusal, once, within the budget, unless it is over
        end
    end
    C->>D: ReadConversations, the rows after
    C-->>H: rows, refusals, undo
```

Each package reaches Gmail through its own `Connector` interface: `conversation.Connector` for the version and the thread calls, `mailsync.Connector` for the list of mailboxes.
`UpdateMessages` takes the token the account's step already holds, so listing the mailboxes costs no second token.
The writes run on the request's own time, not the budget's, since the provider already has the change: that is where the first gap below comes from.
When that list fails, nothing is written and the account's changed conversations are refused as `failed`.
The provider has the change, and the next poll that runs brings it.

## Accepted gaps

A slow provider and a label amplop has not listed yet can push the list past the reserve, the request's last seconds that the budget leaves for the writes and the answer (`budgetReserve` in `provider`).
The account's changed conversations are then refused as `failed` and the answer has no `places`, or, when another account's conversations changed in the same request, it answers 503 `service-busy`.
Nothing wrong is saved either way: the change is at the provider, and the next poll that runs brings it.

The list can save an older mailbox list over a newer one, as a label change can, when two writers list at different times and the earlier list is saved last.
A later sync's list puts it right.
