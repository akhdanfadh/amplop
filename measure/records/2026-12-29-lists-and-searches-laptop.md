# Lists and searches at the laptop size

| | |
|---|---|
| Date | 2026-12-29 |
| amplop built from | c0d7e4f8004e959ba31f06c861a923d45099949c |
| Measured with the files of | c0d7e4f8004e959ba31f06c861a923d45099949c |
| Machine | Ubuntu 26.04.1 LTS, Linux 7.0.0-56-generic, x86_64, 4 cores, 16 GB of memory, Docker 29.10.2 |
| Processor | Intel(R) N100 |
| Mail | 5 members, each with 2000 messages and 0.2 GB, changes since: 0 |
| Seeding tool | commit 679f008688c09091a8fc42c7e142ba4154cbed9b, the mail's SHA-256 23df264c910d562b3a9e523c6ac2da289e1a7ead8d098e8ec84fecc3c9bcdb1c |
| On the disk | content 688.9MB, 12980 files of it from the seeding, database 132.3MB, search index 315.7MB |
| Also running | 0 other containers, together using 0% of one core; load average 0.32, 0.51, 0.51 |

**Passed.**

## The load

5 members at once, each a request for a list, a message, or a search every second, for 600 seconds after a warm-up of 120.
Every tenth is a search, for one word of a subject and for two in turn; the others are lists and messages in turn.
Every other list is the inbox's newest page, the rest any place at any date. The kinds of mail opened take turns too.
Opening a message asks for its conversation, then the content and the HTML of the newest message in it, and of no older one that is unread, as the web app would.
The proxy compressed its answers, as the web app asks for.
3000 actions ran whole (a run needs 3000), and 0 of 6664 answers were not the expected one.

## The numbers

| Request | Limit for 95 of 100 | Sent | Half within | 95 of 100 within | 99 of 100 within | The slowest |
|---|---|---|---|---|---|---|
| The inbox's newest page | 300 ms | 750 | 8.5 ms | 12 ms | 24 ms | 53 ms |
| Any place at any date | 300 ms | 750 | 6.6 ms | 11 ms | 22 ms | 50 ms |
| A message: its conversation | 300 ms | 1200 | 5.7 ms | 10.0 ms | 18 ms | 32 ms |
| A message: its content | 300 ms | 1200 | 2.7 ms | 6.4 ms | 8.8 ms | 13 ms |
| A message: its HTML | 300 ms | 1081 | 2.9 ms | 6.8 ms | 8.7 ms | 18 ms |
| A search | 1000 ms | 300 | 39 ms | 74 ms | 98 ms | 104 ms |
| The unread counts | none | 100 | 8.1 ms | 18 ms | 24 ms | 30 ms |

Opening a message, its requests one after another, by the kind of mail. No limit holds these.

| Mail | Opened | Half within | 95 of 100 within | 99 of 100 within | The slowest |
|---|---|---|---|---|---|
| Automatic mail | 400 | 15 ms | 22 ms | 24 ms | 31 ms |
| Mail between people | 400 | 11 ms | 26 ms | 31 ms | 47 ms |
| A conversation of more than 10 messages | 400 | 13 ms | 17 ms | 22 ms | 28 ms |

## What amplop did meanwhile

| | |
|---|---|
| The load started | 2026-12-29T08:21:41Z |
| Second accounts that synced in every minute | 5 of 5 |
| How far search was behind | 3130 changes: 95 of 100 waited at most 118.1 s for the index, the slowest 131.2 s, and 870 still waited at the end |
| Nightly work during the load | none |
| The daily sweep of the content folder | 0.1 s, on 2026-12-29 08:15 UTC |

## What the numbers mean

At this size amplop answers far inside its limits on this machine: 95 of 100 searches came within 74 ms, where 1,000 ms are allowed, and 95 of 100 requests of every other kind that has a limit within 12 ms, where 300 ms are.

This says little about the target of 100,000 messages and 10 GB for each member, 50 times as much.
Here the mail, the database, and the search index take 1.1 GB together, so all of it fits in the machine's 16 GB of memory.
At the target they take over 50 GB, which does not fit.

Search was behind all the while, as 5 new accounts synced: 870 changes still waited for the index at the end.
Until its turn, new mail is not found by its text, or not at all. No limit holds this; [#278](https://github.com/akhdanfadh/amplop/issues/278) is about it.

The daily sweep was started by hand, with `TriggerSchedule` of DBOS, the library that runs amplop's jobs, and not by its schedule at 02:00 UTC.
It is the same job with the same work: all 12,980 files were over 24 hours old, so it checked each, and it deleted none.

After this commit, amplop turned on a setting of Meilisearch that changes how it uses memory and the disk (`MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE` in `deploy/compose.yaml`), so do not compare the search index's size here with a later record's.
