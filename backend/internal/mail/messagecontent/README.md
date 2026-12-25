# Message content

`messagecontent` keeps what a message holds, its text, files and inline images, and shows it safely.
The bytes, called blobs, sit in a folder of the server, and PostgreSQL's `message_parts` keeps one row for each part of a message, naming its blob.
Its one `Service` answers a member who opens a message, fetches recent messages' bodies in the background, gives search the stored text, and deletes blobs no row names.
Four other packages do the rest: `mailstore` implements `Storage` on PostgreSQL, `messagecontent/folder` implements `Store` on a folder, `provider/google` implements `Connector` for Gmail, and `mailjobs` runs the background jobs.
No feature or job names the folder's package: each uses `Store`, or the part of it that it needs.
Another place to keep content is another implementation of `Store`, a setting for it (`config`), and a change where the server opens the store and hands it on (`runCopy` in `server/run.go`, and `mail.New`).
The backend README says what an operator sees: [the jobs](../../../README.md#message-bodies) and [the folder](../../../README.md#message-content-folder).

## The flow

```mermaid
sequenceDiagram
    participant H as mailapi
    participant J as mailjobs
    participant S as messagecontent Service
    participant P as Connector
    participant O as Store
    participant D as mailstore
    Note over H,D: a member opens a message
    H->>S: View
    S->>D: MemberMessage, only among the member's own accounts
    S->>D: MessageParts
    S->>O: Get each body
    alt a row is missing, or a blob is missing or unreadable
        Note over S: refused here when Gmail is not configured
        S->>P: Message, and PartContent for each text sent apart, within the provider budget
        S->>O: Put each text
        S->>D: SaveMessageParts, the rows and the search job
        S->>D: MessageParts
        S->>O: Get each body
    end
    S-->>H: what to show, and the files to offer
    Note over H,D: a file or an inline image, on its first download, or when its blob can't be read
    H->>S: Part
    S->>P: PartContent
    S->>O: Put
    S->>D: SavePartBlob
    Note over J,D: the body schedule, for accounts with bodies due
    J->>S: DueAccounts, then FetchDue until none are due
    S->>P: Message for each, then the same saves
    Note over J,D: a sync deletes messages
    D->>D: UpdateSyncedMail, the rows go and the deletion job is saved
    J->>O: Delete the blobs the rows named
```

A message has rows for all its parts or none, and none means its content was never fetched.
What a view shows is chosen from the rows (`Choose`), and its HTML is sanitized, each time it is shown, so a better rule reaches stored mail without fetching it again.

## Blobs before rows, and after them

The folder and PostgreSQL share no transaction, so the order of their writes keeps them right.

A save stores the blobs first and then the rows that name them, so a row never names content that was never stored (`save`'s `DESIGN:` paragraph).
A delete goes the other way: the rows go in sync's transaction, which also saves the job that deletes their blobs once it commits.
PostgreSQL itself deletes the rows, since `message_parts` references `messages` with `ON DELETE CASCADE`.
So the statement that deletes a message also reads the blob IDs its parts name, while they are still there (`DeleteMessages` in `mailstore/queries/mailsync.sql`).

That read is why both saves lock the account's sync state, as every sync write does (`withSyncStateLock` in `mailstore/messageparts.go`).
Without the lock, rows that commit while the delete runs go with the message unread, and no job would delete their blobs.

`DeleteUnusedContent` is the backstop: it deletes blobs that no row names, e.g. after a save that failed between the two.

## Content that can't be read

A file can be lost, damaged, or refused by the disk, and all three are repaired the same way, because the provider still has the content.
Opening the message, or downloading the part, fetches it and stores it again under the ID its row names, which replaces the bad file; `SaveMessageParts`, and `SavePartBlob` for a text part, then save the job that indexes the message, so search finds the words again.
Indexing itself never fetches: it leaves the part out and goes on, so one bad file does not hold up a member's search.

## Two names for a part

A part is named by its place in the message's tree and by the provider's own part ID.
The place, the `path` of its row, is what amplop's URLs use: every part has one, while Gmail's ID for the top part is empty, which no URL could carry.
The provider's ID fetches the part's bytes and tells parts apart inside one message.

Gmail also gives a part it sends separately an `attachmentId`.
amplop never stores one or takes one from a request: `Client.PartContent` in `provider/google/content.go` asks for a fresh one each time and says why.

## A stranger's HTML

Stored HTML is as its sender wrote it.
Four layers stand between it and the member, so a gap in one is caught by another:

1. `Sanitize` (`sanitize.go`, and `css.go` for its CSS) writes a copy that holds no script, form or frame, and no remote image unless the member asked.
2. The answer carries a Content-Security-Policy of its own that refuses the same (`mailapi/messagecontent_body.go`).
3. Each address answers only the kind of load it is for, e.g. a body only a frame (`infra/httpapi/fetchdest.go`, and the lists in `mailapi/messagecontent_body.go` and `messagecontent_part.go`).
4. The web app shows the body in a sandboxed frame without scripts (`web/src/features/mail/messages/html-body.tsx`).

An HTML file a message carries never goes this way: `Body` serves only a body the view shows, and a part's address sends everything but plain images as a download, under a policy that lets nothing in it run (`messagePart`).

## Accepted gaps

A large attachment's first download has to arrive from Gmail within the request's own time, and each try starts again from the first byte.
On a slow line it can answer 503 every time.
It takes no provider budget (`provider.WithBudget`), which would only shorten that time.

Blobs a failed save left stay until the sweep finds them.
Until then nothing names them, and no member can open them.

Content whose file is lost, damaged, or unreadable comes back message by message as members open their mail, not all at once, and search misses those words until then.
A disk that can't be read at all for a time is another case: each rebuild of the index meanwhile takes the words of all stored text out of search, and the first rebuild after the disk is mended brings them back, with no message opened.

A bad text that no view shows, e.g. the plain alternative of an HTML message, is fetched again only when a shown body of the message is too.
Until then each indexing leaves it out, and logs it again unless the file is missing.
