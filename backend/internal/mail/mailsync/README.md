# Synchronization

`mailsync` keeps amplop's copy of each connected account's mail metadata and mailboxes equal to its provider's; the provider stays authoritative, so a message gone there is deleted here.
Its one `Service` answers a member's request to sync now, reports where each account's sync stands, picks the accounts the minute's schedule syncs, and runs each step of a full sync or a poll.
It also writes for other features: `UpdateMessages` the messages a conversation action changed at the provider, `RefreshMailboxes` the mailboxes after a label change, and `MarkBodyFailed` when fetching a message's content last failed for good.
Three other packages do the rest: `mailjobs` runs those steps in order as DBOS workflows, `mailstore` implements `Storage` on PostgreSQL, and `provider/google` implements `Connector` for Gmail.
The backend README's [Synchronization](../../../README.md#synchronization) and [Synchronized mail](../../../README.md#synchronized-mail) say what an operator sees: the workflows, the schedule, the tables, the retries, and the log lines.

The types follow JMAP Mail, for the reason [Synchronized mail](../../../README.md#synchronized-mail) gives: a mailbox is a named set of messages with an optional `Role`, a message is in a set of mailboxes, and read and starred are flags on the message.

## The flow

```mermaid
sequenceDiagram
    participant J as mailjobs
    participant S as mailsync Service
    participant P as Connector
    participant D as mailstore
    Note over J: amplop.sync-schedule, every minute
    J->>S: Due, the step pick due syncs
    S->>D: DueSyncs
    loop each complete account, probeConcurrency at once, within probeBudget
        S->>P: Position
        alt the position did not move and no failure is recorded
            S->>D: ConfirmSynced, one row
        else it moved, or a failure is recorded
            Note over S: the account is due
        end
    end
    S-->>J: the accounts due
    J->>J: enqueue amplop.sync for each
    J->>S: Plan
    alt complete, so a poll
        loop each page of changes
            J->>S: ReadChanges
            S->>P: Changes
            loop each part of the page
                J->>S: ApplyChanges
                S->>D: UpdateSyncedMail
            end
        end
        J->>S: Recheck, and poll again when a member asked since
    else any other status, or the position expired, so a full sync
        J->>S: StartFullSync
        S->>D: UpdateSyncedMail, a new generation
        loop each page of the window
            J->>S: CopyPage
            S->>D: UpdateSyncedMail
            Note over J,S: a poll during the copy every pollEveryPages pages
        end
        loop until none are left
            J->>S: DeleteEarlier
        end
        J->>S: FinishFullSync
    end
```

The order of the steps, their names, and their retries are `mailjobs`' (`mailjobs/mailsync.go`), since DBOS saves each step's result under its name and a resumed run reads them back.
Only a step that calls the provider takes an access token, from `connectedaccount.Service.Token`, so a stopped account stops at the next such step and no saved step result holds a token.
The others take none; `DeleteEarlier`'s comment says why.

## Why it works this way

**One lock, at READ COMMITTED.**
Every write of an account's mail but one ("A failed body is marked without the lock", below) goes through `Storage.UpdateSyncedMail`, which locks the account's sync state before any of its mail rows, then passes the locked state to a rule that returns the change to write.
Sync's steps write this way, and so do label changes and conversation actions, through `RefreshMailboxes` and `UpdateMessages`, so one account's writes run one after another without `SERIALIZABLE`'s retries.
Both take the access token from their caller, which took one for its own provider calls within the request's budget, and both keep the sync state as they found it.
The lock order every transaction follows, and why READ COMMITTED, is in `internal/infra/postgres/doc.go`.
Each rule is a pure function of the locked state, e.g. `changesApplied` or `fullSyncFinished`, and the callback reads the clock once the state is locked, so the time a rule writes is never older than one written while it waited.

**A generation stamp, not a clock.**
Each full sync starts a generation, and each message records the generation that last saved it.
`DeleteEarlier` then deletes the messages this generation did not save, a batch at a time, without comparing clocks.
A step writes only while the account still runs at its generation (`isRunning`), so a full sync a newer one took over stops at its next step.

**The provider's version per message.**
Each message keeps the provider's change number its state was read at, which grows with every change.
An update read at an older version than the stored one is skipped, so an action's late answer never undoes a newer change a poll brought in.
A save is written whatever its version: a full sync's stale save is followed by a poll from before it, which brings the newer state back.

**A poll moves the position last.**
A poll reads each page of changes once, recording only IDs, and applies it in parts of at most `applyWrites` or `applyFetches` messages, so a page naming thousands of messages is applied in short steps a resumed run continues.
Only the last part of the last page moves the stored position, and every part writes only while the account is still as the poll expects (`PollFrom`), so a poll stopped for good starts over from the stored position.
`changesApplied` says why the last part may find its own position already written.

**Every step may run twice.**
DBOS runs a step again when a worker stopped before recording it.
`StartFullSync` run twice only starts a newer generation, which the later steps share.
Every later step writes only while the account is as it expects: a full sync's steps while their generation runs, a poll's parts while the account is as `PollFrom` says.

**An ending saved as a value.**
A step returns how its error ended the sync as a value (`stepResult` in `mailjobs/mailsync.go` says why), and `EndingOf` and `FailureOf` decide it from the error.

**Sync now rechecks by the stored request time.**
`Plan` records the request time it read, and `Recheck` compares the stored value with it (`requestedSince` says why not a clock).
A request that lands while a poll runs joins that run, which polls once more, so a read of the provider starts after the request.
A request after the run's last look finds the run and starts none; the next minute's probe starts its poll.
An account with a failure recorded whose probes keep failing waits instead for a probe that succeeds or, after a failed full sync, for `FailedRetryAfter`; the provider is failing then anyway.
amplop does not track when a request is answered: that would take exact bookkeeping across the server's and the worker's clocks.

**Runs that overlap.**
amplop asks DBOS for no run of a minute the worker missed (`registerSyncSchedule` in `mailjobs/mailsync.go`); DBOS may still start late ones together (`Worker.AddSchedule` in `infra/dbosutil/schedule.go` says when).
Those that overlap in one worker share one pass (`Due`), whose probes run at most `probeConcurrency` at once, each read within `probeTimeout`, all within `probeBudget`; each minute's passes start at another account (`rotated`), so a long list is probed over several minutes.

**A skipped confirmation.**
A quiet account is confirmed by its own one-row statement right after its probe, under the pass's budget, only forward and only while the account is still complete at the probed position with no failure.
A confirmation that fails or that the budget cuts short is logged as `sync confirmation skipped` and skipped: the next minute's probe confirms the account again, and the accounts this run found due still start.
Failing the run instead would hold back every account's sync for one account's bookkeeping.

**A failed body is marked without the lock.**
`MarkBodyFailed` is the one write of a message that goes around `Storage.UpdateSyncedMail`: a single statement that sets `body_failed_at`.
Synchronization neither reads nor writes that column, and a mark on a message deleted meanwhile changes no row, so there is nothing to hold a sync back for.

**The window reaches back to the oldest stored message.**
A full sync copies `Window` back, or from just before the oldest message the copy holds when that is older (`windowStart` says why).
