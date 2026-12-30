# Search

`search` finds a member's messages through Meilisearch, which holds a derived index: a searchable copy that can be made again from PostgreSQL and the stored message text.
Its one `Service` answers Search Conversations, and its other methods are steps of the jobs that keep the index in step with the member's mail.
Six other packages do the rest: `mailapi` answers the operation, `mailjobs` runs the jobs, `mailstore` implements `Storage` on PostgreSQL and saves the jobs, `messagecontent` reads the stored text, `search/meilisearch` implements `Index` on Meilisearch, and `server` applies the index's settings when a worker starts (`applySearchSettings` in [`server/jobs.go`](../../server/jobs.go)).
The backend README says what an operator sees of [the jobs and the rebuild](../../../README.md#search-index).

## A search

The index finds, and PostgreSQL decides what is shown.
The index may lag behind the member's mail.
What the index finds is read again before anyone sees it, so a message deleted since, or moved out of the place, is dropped, and the page holds fewer results than its limit.
What the index does not hold yet, e.g. mail that just arrived or a conversation just moved into the place, is not found at all until its job has run.
The total is the index's own, so it is off until then too.

```mermaid
sequenceDiagram
    participant H as mailapi
    participant S as search Service
    participant D as mailstore
    participant M as search/meilisearch
    H->>H: refuse an empty date range, then take one of the member's slots
    H->>S: Search, apart from the request
    S->>D: OwnsAccount and LabelIDs
    Note over S: an account or a label not the member's ends here
    S->>D: RoleMailboxes
    Note over S: each place becomes a scope, places with no mailbox end here
    S->>M: Search
    M-->>S: messages, one for each conversation, and where they matched
    S->>D: FoundMessages, the member's own, in one snapshot
    S-->>H: those a place still shows, in the index's order
    H->>H: give the slot back, byte positions become UTF-16 units
```

A member may have only a few searches running at once, each in one of their slots (`runningSearches` in `mailapi/search.go`).
A search keeps its slot until it ends, at the latest at its timeout, not until its client leaves; Meilisearch may work on past that, but amplop stops waiting.
When Meilisearch answers a status its client sends again (`clientOptions`), the connector asks a few times more, so the answer that search is unavailable comes seconds later, and the search keeps its slot meanwhile.
A Meilisearch that refuses the connection is not asked again.

## Keeping the index in step

Each write in this table saves, in its own transaction, a job that names what it changed, so the job commits with the change and a rollback drops it.

| Write in `mailstore` | Job | For |
|-|-|-|
| `UpdateSyncedMail`, by a sync or a member's action | `amplop.search-indexing` | the messages saved, updated or deleted, and every message of their threads |
| `SaveMessageParts`, a body stored | `amplop.search-indexing` | the message |
| `SavePartBlob`, a text body the provider sends apart | `amplop.search-indexing` | the message |
| `DeleteConnectedAccount` | `amplop.search-account-removal` | the account |

A sync that only drops a label saves none, which leaves [an accepted gap](../label/README.md#accepted-gaps).

A job never holds mail.
When an indexing job runs, `IndexMessages` reads its messages as PostgreSQL holds them then, writes the ones it finds, and deletes the rest, so whichever of a member's runs comes last writes the latest state.
That needs a member's runs to go one at a time: every job that writes to a member's index, a rebuild's too, runs in the member's own partition of one queue (`addSearchQueue` in `mailjobs/mailjobs.go`).

## A rebuild

Jobs change only the messages that change, so an index that was lost or went wrong stays so until it is rebuilt.
The run that rebuilds every member (`runSearchRebuild` in `mailjobs/search.go`) takes the owners from `OwnersToRebuild`, then goes through them one at a time: it saves a run in the owner's partition, and waits until it ended.
`RebuildOwner` then compares one member's index with storage and writes it in place; its comments number the steps.
It writes the whole mailbox in one `Upsert`, which applies the index's settings once and sends the documents in batches, one at a time (`batchWriter` in `meilisearch/documents.go`).

Every request to Meilisearch has a time limit (`requestTimeout` in `meilisearch/meilisearch.go`), and so has the wait until a write is applied (`taskTimeout` in `meilisearch/task.go`).
Past either, a job's step fails and is tried again.

## Changing a document's fields

A document written by an earlier release stays as it was until its message or thread changes again, which writes it whole, or a rebuild succeeds.
`docker/upgrade.sh` runs a rebuild but keeps the new release when it fails, and the nightly rebuild then tries again.
Each change below follows from that gap, which is minutes when the rebuild succeeds:

- **Remove a field** in two releases, as with a column: first stop searching, filtering and sorting on it, then stop writing it.
  An upgrade that goes back to the previous image then never runs code that needs a field the new documents lack.
  An image from before both releases still searches on the field, so until a rebuild under it, e.g. the nightly one, writes the field again, it finds those documents less well, and a filter on the field misses them.
- **Add a field**, or change a rule that fills one, e.g. which parts count as attachments, knowing that a filter on it misses the older documents until the rebuild.
  When that matters, ship the field and its filterable setting (`indexSettings` in [`meilisearch/settings.go`](meilisearch/settings.go)) one release before the filter that uses it.
- **Never change what a field holds**: add a field under a new name instead.
  When `internal_date` went from seconds to milliseconds, old documents fell inside every `before` and outside every `since` until the rebuild.

Until the first release, a change or a removal goes in one release, with a rebuild or wiped data.

## Choices rejected

- Search inside PostgreSQL, with no second service: see [The search index](../../../../docker/README.md#the-search-index).
- One index for all members, told apart by a filter alone: see `Index` in `meilisearch/meilisearch.go`.
- Meilisearch's own list of match positions, instead of marks in the text: see `Search` in `meilisearch/search.go`.
- Filters typed into the words, e.g. `from:`: each is a parameter of its own that the client builds, so no text a member types is read as one.
