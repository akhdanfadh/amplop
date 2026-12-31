# amplop backend

The Go server: the `amplop` command, its HTTP API, the built web app it
serves, its background work, and its database code. Running `make` in the repository root lists a
shortcut for most commands here.
`amplop` with no arguments lists its commands; `commands` in `cmd/amplop/main.go` holds them, with the rule that names them.
A second program, `amplop-seed`, fills a stack with made-up mail to measure amplop on, and no release holds it: [Measuring amplop](../measure/README.md).

## Run the server

`amplop start` runs one process, a **copy** of amplop, in the **role**
`AMPLOP_ROLE` names:

- `all`, the default: the copy answers the API, serves the web app, and
  runs the [background work](#background-work).
- `api`: it answers the API and serves the web app; another copy runs the
  background work it saves.
- `worker`: it runs the background work and answers only its two health
  checks.

Every role needs PostgreSQL; see Local services in `CONTRIBUTING.md`.
A copy applies the pending [migrations](#migrations) at its start, before it serves.
From the repository root, start the development server with the settings in `.env`:

```sh
make backend-start
```

Or, to rebuild and restart the server whenever a Go file changes, use
[Air](https://github.com/air-verse/air), at the version the `Makefile`
pins, from the repository root:

```sh
make dev-backend
```

Edits to `_test.go` files do not trigger a restart. The first run builds
Air. Air passes its shell's environment to `amplop start`;
`make dev-backend` loads `.env` first. Air stops the running copy with
SIGINT and starts the rebuilt one once it has exited ([Timeouts and
shutdown](#timeouts-and-shutdown)). `make dev` runs `make dev-backend`
beside the web app's Vite.

In another terminal, check that the process runs, and that it serves:

```sh
curl --fail-with-body http://127.0.0.1:8080/api/v0/health
curl --fail-with-body http://127.0.0.1:8080/api/v0/ready
```

Expect HTTP 200 from each, with:

```json
{"data": {"status": "ok"}}
{"data": {"status": "ready"}}
```

The first answers from the copy's first step on.
The second answers 200 only while the copy is **ready**, from the end of its start until it is asked to stop, and 503 before and after.
Neither asks the database.

`amplop check-health` and `amplop check-ready` make the same requests to the address `amplop start` listens on
(`AMPLOP_HTTP_ADDR`; an all-interfaces address such as `0.0.0.0:8080`
reaches this machine), within `healthTimeout` (`cmd/amplop/health.go`) and with no proxy. Each exits 0 if the
answer is HTTP 200 and 1 otherwise, printing the reason. They read no other
setting, so they need no secrets. The container image runs `check-ready` as its
health check, since the image has no `curl`.

## Background work

Work that outlasts a request, or must happen even if a process stops
halfway, runs as jobs on [DBOS](https://docs.dbos.dev). DBOS saves each
piece of work as a **workflow** in PostgreSQL, in the `dbos` schema, and
records each finished **step**, so a stopped workflow resumes where it
left off. The **worker** is the part of a copy in the role `all` or
`worker` that runs workflows; a copy in the role `api` runs none. Every
role saves a workflow with the change that needs it, e.g. a [password
reset link](#password-reset-emails) with its request, through its area's
jobs client, e.g. `identityjobs.Client`, so every role needs the
workflow tables, which its start creates or upgrades with the
[migrations](#migrations). DBOS keeps its workflow state in
PostgreSQL, so amplop runs no message broker.

DBOS's own `DBOS__APPVERSION` and `DBOS__VMID` would replace the version
and the name that decide which work a worker resumes (see below), so a
copy that runs jobs refuses to start while either is set.

Every amplop command, `amplop start` in every role included, runs in UTC whatever the
machine's time zone, so its log times are UTC. DBOS names each scheduled
run after its time with the local offset, so workers in different zones
could otherwise name one hour's run twice, and run it twice when one
takes over from another.

A copy that runs jobs first answers that it is [not
ready](#timeouts-and-shutdown). It then takes its [name's
lock](#which-worker-resumes-what), before it changes anything, so a
copy refused for its name changes nothing. It updates the database, which
[refuses](#migrations) one it may not run on, takes the [copy
lock](#migrations), and opens the database and the [message content
folder](#message-content-folder), as a copy in the role `api` does,
sends the [search index](#search-index)'s settings, checks the
[encryption keys](#encryption-keys), as every copy does, which can
refuse the start, and launches DBOS, which resumes the worker's
unfinished workflows before it takes queued and scheduled ones. Then it
is ready.
It does not wait for Meilisearch to apply the settings:
`applySearchSettings` in
`internal/server/jobs.go` says how it waits for them in the background,
logs a failure, and tries again.

A copy that runs jobs answers `GET /api/v0/ready` with HTTP 200 once DBOS
has launched. That says the copy
started, not that its worker is still making progress: DBOS exposes no
state of its queue loop to check. A copy in the role `worker` serves
the two health checks alone. `amplop check-ready`, run with the copy's
`AMPLOP_HTTP_ADDR`, checks any role.

Ctrl+C or SIGTERM stops a copy as [Timeouts and
shutdown](#timeouts-and-shutdown) says: it shuts DBOS down while
requests drain. DBOS cancels the running workflows and waits for each
stage of its shutdown, up to `stageTimeout`
(`internal/infra/dbosutil/dbosutil.go`) each. A workflow cancelled this
way is not marked failed: it stays pending. So does one whose worker was
killed or lost power. Only DBOS's own shutdown leaves a workflow
pending; DBOS marks one cancelled any other way as `CANCELLED`, which no
worker resumes, so once a worker is open, no signal cancels the context
DBOS runs on.

### Which worker resumes what

Work waiting in a queue belongs to no worker: every worker polls the same
queue tables, and each workflow goes to exactly one of them. Scheduled
runs are shared the same way: one worker, the holder of DBOS's background
lock, gives each an ID made of its schedule's name and time, and puts it
on DBOS's internal queue. Once a worker starts a workflow, though, the
workflow belongs to that worker's `AMPLOP_WORKER_NAME` until it
finishes.

When a worker starts, it puts every pending workflow of its own name back
on the queue, and they resume from the first step that had not finished.
So a step can run twice when a worker stops during it. DBOS does not check
whether another worker with that name is still running it, and nothing hands
a workflow to a worker with another name, except the update after a
[recorded restore](#migrations): the worker may never start again, so the
update settles its pending workflows (`settlePending`,
`internal/infra/postgres/restore.go`, says how). Therefore:

- Keep the name when restarting or replacing a copy that runs jobs.
- Never run two copies that run jobs under one name: each start would
  rerun the other's running workflows, side effects and all, e.g. a
  second email. amplop refuses it: a copy that runs jobs holds a
  PostgreSQL advisory lock (a lock on a name amplop picks, which
  PostgreSQL frees when the connection that took it ends) on its name,
  and a second copy under that name stops at once with an error naming
  it, and is never ready, in the role `all` too. A copy whose connection
  to that lock ends stops at once, without the stop delay, and exits with
  an error, since another copy may take the name from then on. So does a
  copy in any role that loses the [copy lock](#migrations): its database
  may have been replaced under it.
- Run a connection pooler between amplop and PostgreSQL, if any, in
  session mode: in transaction mode it hands the PostgreSQL session of
  either lock to other clients.
- A worker removed for good leaves its started workflows pending. Start a
  copy in the role `worker` with its name, e.g.
  `AMPLOP_WORKER_NAME=worker-2`, to finish them. That copy also takes
  new work under the name, and its stop leaves whatever it was running
  pending again, so stop it, count what is pending under the name with
  this query in `psql`, and start it again until a stop leaves none.
  DBOS's `ResumeWorkflow` also queues one for any worker, but only once
  the old copy is surely gone.

  ```sql
  SELECT count(*) FROM dbos.workflow_status
  WHERE executor_id = 'worker-2' AND status = 'PENDING';
  ```

### Scaling

Run one worker and raise how many workflows it runs at once. A worker runs
each workflow in its own goroutine, so more worker processes on the same
machine do no more than more concurrency in one. A second worker is worth
it for another machine, or to keep one kind of work apart from another,
and it needs its own stable name. Concurrency is a DBOS queue setting, kept
in the database and re-read by workers about every second, so the API
could change it at runtime, e.g. from an admin setting. No queue needs
that yet; the first job that does adds the setting. A worker starting
keeps a queue's saved settings rather than resetting them, so a change
to a queue's options in code needs its own update.

Each copy opens these PostgreSQL connections: amplop's own pool, its
DBOS client's pool, the one connection that holds the [copy
lock](#migrations), and, in a copy that runs jobs, the worker's DBOS
pool and the one connection that holds its name's lock.
amplop's pool takes pgxpool's default size
([`pool_max_conns`](https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool#ParseConfig)).
The client's pool takes `clientPoolSize`
(`internal/infra/dbosutil/client.go`), and the worker's `workerPoolSize`
(`internal/infra/dbosutil/worker.go`). A `pool_max_conns` parameter in
`AMPLOP_DATABASE_URL` sizes all three pools at once, and DBOS's
[FAQ](https://docs.dbos.dev/faq) asks for no value below 5. Count every
copy's pools against PostgreSQL's `max_connections`. The pools DBOS runs
on, the client's, the worker's, and `migrate`'s, end a transaction left
idle for `idleTxTimeout` (`internal/infra/postgres/postgres.go`,
`idle_in_transaction_session_timeout`), as DBOS's own pools do, unless
the server gives that setting a non-zero value, e.g. through
`ALTER ROLE`. One worker also holds DBOS's background lock in an open
transaction on a connection of its pool, with DBOS's own idle limit.

DBOS records a version on every workflow and resumes only workflows of its
own version. amplop fixes that version at `1` instead of DBOS's default, a
hash of the binary, so a new release resumes what the previous one left
unfinished. A workflow whose steps change must therefore still finish the
runs an older release started, e.g. with
[`dbos.Patch`](https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
Before the first release no such run exists, so a change to a workflow's
steps needs no patch. From the first release on, it does.

### Scheduled cleanup

Each cleanup deletes one kind of rows nobody can use any more, on a
schedule of its own named `amplop.cleanup.<name>`, which starts the
workflow `amplop.cleanup` with the cleanup's name:

| Schedule | Deletes |
|---|---|
| `amplop.cleanup.registration-links` | registration links that have expired |
| `amplop.cleanup.attempts` | attempts that no limit counts any more |
| `amplop.cleanup.succeeded-workflow-runs` | runs that succeeded, as [Inspecting workflows](#inspecting-workflows) describes |
| `amplop.cleanup.failed-workflow-runs` | runs that failed, likewise |
| `amplop.cleanup.email-verification-links` | email verification links that have expired |
| `amplop.cleanup.password-reset-links` | password reset links that have expired |
| `amplop.cleanup.sessions` | sessions that have expired, by either limit |
| `amplop.cleanup.sign-in-challenges` | sign-in challenges that have expired |
| `amplop.cleanup.waiting-backup-codes` | backup codes that stopped waiting to be saved |
| `amplop.cleanup.connect-states` | [Gmail connect states](#connecting) that have expired |
| `amplop.cleanup.unused-message-content` | blobs of the [message content folder](#message-content-folder) that no message part names and that are too old to belong to a save still under way |

Registration links and attempts are deleted most often, because a row can
hold data about someone who may not be a member: an email address, or the
address prefix of whoever asked. An attempt's row says when no limit
counts it any more (`expires_at`). Runs go as often, for their number.
The other rows hold no one else's data and wait longer.
When each cleanup runs is the cron its schedule was saved with, read in
UTC:

```sql
SELECT schedule_name, schedule, status
FROM dbos.workflow_schedules
ORDER BY schedule_name;
```

A cron here has six fields, with seconds first: `0 0 2 * * *` is every
day at 02:00.

A cleanup deletes a row only some time after it expired (each feature's
and `attemptstore`'s `cleanupGrace`): the time covers a worker clock
running ahead of the API's, which checks expiry and limits with its own
clock. No request deletes one of these rows for being old, except a
sign-in: it deletes its own member's expired sessions and sign-in
challenges, which keeps the challenges few however often someone signs in.
A member's sessions are bounded by `session.MaxSessions`. Backup codes
that stopped waiting also go when their member's two-factor setup or codes
change. Their cleanup leaves the enrollment they belonged to, so its
member can be told that it expired. A cleanup deletes one batch per step
(each feature's and `attemptstore`'s `cleanupBatch`) until a step finds
fewer, and stops after a fixed number of steps (`maxCleanupBatches` in
`internal/infra/dbosutil/cleanup.go`); anything left waits for its next
run. Rows of its own table that a request is using are skipped, not
waited for; a deleted session's connect states go with it and are waited
for. A cleanup that fails logs `cleanup failed` and ends its own run in
error; the others are not affected, and its next run tries again. amplop
asks for no run of an interval the worker missed: the next run deletes
what that one would have. Late runs DBOS starts together
(`Worker.AddSchedule` in `internal/infra/dbosutil/schedule.go` says when)
run side by side, which harms nothing (the comment on `AddCleanup` says
what it does to their counts). Deleting is tidying, not protection:
redeeming refuses an expired link whether or not its row is still there.
While the worker is down, expired rows simply stay longer.

The content sweep deletes one batch of blobs a step (`unusedBatch`): what
a save that failed between storing content and saving its rows left
behind, and what a [content deletion](#content-deletion) that gave up
left. A blob too old to belong to a save still under way is one older
than `unusedAge` (`internal/mail/messagecontent/unused.go`). Each sweep
step lists the folder from the start, so a large folder costs one listing
per run. Each run logs `deleted expired rows` with its cleanup's name and
a count when it deleted any, and records the count as its output.

### Recovery notice

The workflow `amplop.recovery-notice` tells every administrator about a
host recovery; see
[`internal/identity/recovery/README.md`](internal/identity/recovery/README.md).

### System email change notice

The workflow `amplop.system-email-change-notice` tells every administrator
that a save replaced the system email settings; see
[`internal/identity/systememail/README.md`](internal/identity/systememail/README.md#how-a-change-is-told).

### Restore notice

The workflow `amplop.restore-notice` emails one member that amplop was
restored from a backup. The
[`restorenotice`](internal/identity/restorenotice/restorenotice.go) package
says why there is an email beside the notice in the app.

### Password reset emails

The workflows `amplop.password-reset-link` and
`amplop.password-changed-notice` send the link a password reset request
asked for, and tell an account's owner that a reset changed their
password; see
[`internal/identity/passwordreset/README.md`](internal/identity/passwordreset/README.md).

### Account removal

The workflow `amplop.account-removal`, run from the queue `amplop.google`,
finishes what removing a Gmail account leaves to do once its row is gone:
so far, asking Google to end amplop's permission. A
[disconnect](#disconnecting) deletes the account, moves its sealed refresh
token to an `account_removals` row, and saves the job, in one transaction,
so the job's input is only the removal's ID and the token never sits in
DBOS's tables. The same transaction saves the deletion of the account's
stored content, a job of its own (see [Content deletion](#content-deletion)),
so a content folder that fails never holds the revocation.
Google work in the background runs on `amplop.google`;
members' sends have a queue of their own, so they never wait behind it
(see [Sending a message](#sending-a-message)).

Its step, `revoke token` (`connectedaccount.Service.Revoke`), first
checks whether another member has connected the same Google account: a
revocation ends the Google account's whole grant to amplop's Google
project, theirs included, so it is then left alone (`shared`). Otherwise it
opens the token, sends it to Google's revocation endpoint in the request
body, and deletes the removal (`revoked`). Google answers a token it no
longer knows, e.g. one already revoked, with 400 `invalid_token`, which
counts as revoked, so a step that runs twice is harmless. A token no key
opens is dropped (`unreadable`). Any other failure is retried as
`RevokeRetries` says (`mailjobs.DefaultWaits`); after that, `discard
token` deletes the removal unrevoked, so no sealed token is kept, and
the token lapses unused. The run logs `account removal` with the
`removal_id` and its outcome, or `account removal failed` with an error
holding only Google's status and OAuth error code.

The worker registers the workflow, and listens to `amplop.google`, only
when `AMPLOP_GOOGLE_CLIENT_ID` and `AMPLOP_GOOGLE_CLIENT_SECRET` are set
(`connectedaccount.Service.Offers`), once for the queue's three jobs.
DBOS would otherwise claim a removal it cannot run for that worker, and
no other worker could take it. Removals saved while the settings were set
wait in the queue, with their sealed tokens, until a worker that has them
runs; one that never does leaves them there. While they wait, a start needs
the key of each.

### Content deletion

The workflow `amplop.content-deletion`, run from the queue `amplop.content`,
deletes the stored content of messages synchronization deleted. A sync
write that deletes messages with stored content saves the job in its own
transaction (`UpdateSyncedMail`), with the account's ID and the blob IDs
the deleted parts named. Saving it only adds a row to DBOS's queue, which
no worker sees until the transaction commits; a rollback removes it with
the rest. So the blobs go only once the rows that named them are gone.
Its one step, `delete content`, deletes them from the
[message content folder](#message-content-folder), which takes a blob
already gone as deleted; it is retried as `ContentRetries` says
(`mailjobs.DefaultWaits`). A run that gives up logs `content deletion
failed` and fails; the daily sweep of unused content then deletes those
blobs ([Scheduled cleanup](#scheduled-cleanup)).

The workflow `amplop.account-content-deletion`, on the same queue, deletes
a disconnected account's whole folder. A [disconnect](#disconnecting)
saves it, with the account's ID, in the transaction that saves the
[account removal](#account-removal); it is a job of its own so that
neither waits on the other's service, and so a worker without Google
settings still runs it. Its one step, `delete account content`, is
retried the same way; a run that gives up logs `account content deletion
failed`, and the sweep deletes the blobs too, since the account's part
rows went with it.

The worker saves these jobs from its own steps, so it opens a DBOS client
for its storage, as the API does: DBOS refuses a workflow's own context in
a caller's transaction. Every worker runs the workflow and listens to
`amplop.content`.

### Sending a message

The workflow `amplop.outgoing-message`, run from the queue
`amplop.google-send`, sends a member's outgoing message;
[`outgoingmessage`'s README](internal/mail/outgoingmessage/README.md) says
how. Saving the message saves the job in the same transaction, under the
workflow ID `amplop.outgoing-message/<message id>`, so a message has one
send and an operator finds it by the message's ID; its input is only that
ID. Sends have their own queue: a run keeps its place in a queue's limit
until it ends, and priority only orders runs still waiting, so on
`amplop.google` a send could wait hours behind long jobs once that queue
has a limit. Neither queue has one yet.

Its steps, as `dbos.operation_outputs` names them: `prepare send` notes
where the mailbox stands, `send message` sends the message once, and after
a send Gmail did not answer, the run waits for `CheckDelay` and `check
sent` looks for it in Sent. A step that keeps failing ends with `give
up`: a message that was waiting fails with `gave-up`, so it was never
sent, and one being sent becomes `unknown`, so the member looks in
Gmail's Sent before sending it again. A `give up` that keeps failing
too, e.g. with the database down, is tried again after each
`GiveUpDelay` until it is saved, since a run that ends with an error is
not resumed: during an outage a run stays unfinished.

`prepare send` and `send message` are retried as `SendRetries` says, and
`check sent` as `CheckRetries` says; `mailjobs.DefaultWaits` holds these
and the two delays above, each with its reason. The run logs `outgoing
message` with the `message_id` and the status it ended with, a warning
unless `sent`, or empty for a message that went with its account;
`outgoing message step failed`, a warning with an error that holds only
Gmail's status and reason code; and `outgoing message give up failed`, a
warning, for each `give up` round that failed. The worker registers the
workflow, and listens to `amplop.google-send`, only when the Google
settings are set, as for account removal: without them a waiting message
stays queued for a worker that has them.

### Synchronization

Every sync of a connected account's mail is the workflow `amplop.sync`, run
from the queue `amplop.google`, as [Synchronized mail](#synchronized-mail)
describes. Its input is only the account's ID. DBOS refuses a second sync
of an account while one is queued or running (its deduplication ID,
`sync-<account ID>`), so a poll and a full sync of one account never run
at once. [Connecting](#connecting) an account saves its sync state,
`waiting`, and its first sync, in the transaction that saves the account.
The enqueue runs in a savepoint (`mailjobs.Client.EnqueueSync`): DBOS refuses
its return-existing policy inside a caller's transaction, and its
duplicate would abort the whole transaction, so a sync already queued or
running rolls back only the savepoint and keeps its place.

A run polls a `complete` account, applying what changed in Gmail since
the stored position, and runs a full sync of any other, copying the
account's mail of the window (`mailsync.Window`) again. A poll that Gmail
answers 404, for history it no longer keeps, goes on into a full sync in
the same run. The run's output names the kind it ran, `poll` or `full`,
and the status it left. How the steps work, and why, is in
[`internal/mail/mailsync/README.md`](internal/mail/mailsync/README.md).

**The schedule.** The workflow `amplop.sync-schedule` runs at the start
of every minute, in UTC (the schedule `amplop.sync.minutely`). amplop
asks for no run of a minute the worker missed, and late runs DBOS starts
together (the comment on `Worker.AddSchedule` says when) share one check
of the accounts in each worker. A run starts a sync of each account
whose member is active and which needs no reconnect, and that is
`waiting`, `running`, `failed` `mailsync.FailedRetryAfter` ago or
longer, or `complete` with a failure recorded or a position at Gmail
(`users.getProfile`, 1 unit) that moved; reading that position is the
account's probe. So a reconnect, a reactivation, or a passing outage
needs no code of its own, and a `running` account whose run ended
without recording how gets a new full sync, while DBOS gives back one
that still lives. A `complete` account with nothing new is confirmed
instead: its `last_synced_at` moves to when Gmail answered, so
`last_synced_at` means when amplop last confirmed its copy, and a time
minutes old on a `complete` account means syncing stopped. A
confirmation that fails is logged as `sync confirmation skipped` with
the `account_id`, and the next minute's probe confirms the account
again. An idle account then costs one run a minute in all, the
schedule's, and 1 unit of its Gmail quota;
[message bodies](#message-bodies) have a minute's schedule of their own.

**Sync now.** `POST /api/v0/connected-accounts/{id}/sync`
(`mailsync.Service.Request`) enqueues `amplop.sync` for one of the
member's accounts at once, skipping the minute's wait, the probe, and
the wait after a failure; the plan still chooses poll or full sync. One
transaction refuses another member's account and one that needs
reconnecting, allows one request per account per
`mailsync.RequestWindow`, records `sync_requested_at`, and enqueues as
above. A request that lands while a poll runs makes that poll read
Gmail once more before it ends.

A running full sync's progress is not stored: the list counts the
account's messages stamped with its generation, through the account's
message index, which a repeated page or a poll during the copy counts
once each. How a step's error ends the sync is `mailsync.EndingOf`:

| Error | Retried | Then, for a full sync | Then, for a poll |
|---|---|---|---|
| The account needs reconnecting, or its member is deactivated | no | `wait`: back to `waiting`, until the member reconnects or is reactivated | nothing to record |
| The account was disconnected, or another sync took over | no | nothing to record | nothing to record |
| Gmail no longer keeps the history asked for (404) | no | | a full sync, in the same run |
| The refresh token no key opens | no | `fail`: `failed`, `token-unreadable` | `poll fail`: `token-unreadable` |
| Gmail failing, e.g. `provider.ErrBusy`, or Google's token endpoint failing (`connectedaccount.ErrRefreshFailed`) | within the step, as `SyncRetries` says (`mailjobs.DefaultWaits`) | `fail`: `failed`, `provider` | `poll fail`: `provider` |
| Anything else, e.g. the database, also while taking a token | the same | `fail`: `failed`, `internal` | `poll fail`: `internal` |

Gmail's 401 for an access token it no longer accepts is retried like
Gmail failing. The `google` client has already dropped the token from
`connectedaccount.Service` (below), so the retry trades the refresh
token again: a grant the member revoked then ends as needing a
reconnect.

A failure records its time, `failed_at`, and fails the run, so DBOS
keeps it as long as any failed run ([Inspecting
workflows](#inspecting-workflows)). The run logs `sync step failed` with
the step and an error holding only Gmail's status and reason code when a
step runs out of retries, then `full sync failed` or `poll failed` with
the failure, or `full sync ended`, `poll ended`, or `sync ended` with
how it ended otherwise; each line carries the `account_id`.

A sync stopped with its worker resumes at the step it stopped in (see
[Which worker resumes what](#which-worker-resumes-what)): updating the
containers copies nothing twice, and polls go on from the stored
position. The worker registers both workflows and the schedule, and
listens to `amplop.google`, only with the Google settings, as for the
[account removal](#account-removal); without them it deletes the schedule
an earlier start saved.

### Message bodies

The workflow `amplop.message-bodies`, run from the queue `amplop.google`,
fetches the content of recent mail in the background, so a member opens
it without waiting and search finds it by its text. Its input is only the
account's ID: the account's own data lists what to fetch. A message needs
its body while it has no part rows, Gmail received it within
`mailsync.Window`, it is in no Spam or Trash mailbox (those stay
metadata only), and its fetch has not failed for good within
`retryFailedAfter` (`internal/mail/messagecontent/bodies.go`;
`body_failed_at` holds when).

The workflow `amplop.message-bodies-schedule` runs at the start of every
minute, in UTC (the schedule `amplop.message-bodies.minutely`), and its
step `pick due bodies` (`messagecontent.Service.DueAccounts`) lists the
accounts whose member is active, which need no reconnect, and whose full
sync is `complete`, and keeps those with a message needing its body.
For each, it enqueues `amplop.message-bodies`, keeping one already queued
or running (its deduplication ID, `message-bodies-<account ID>`); its
output is how many it asked for. Bodies so wait for an account's first
copy, which with the whole pace fills the mail list up to four times as
fast. A later full sync, after Gmail dropped the account's history, can
start while a body run is going; the run keeps on, sharing the pace
(amplop accepts this). A pick that fails fails the run, and
an enqueue that fails is skipped; they log `message body check failed`
or `message body fetch not started`, and the next minute tries again.

Each step, `fetch bodies` (`Service.FetchDue`), takes an access token
and the newest messages that need their body, `bodyBatch` of them
(`internal/mail/messagecontent/bodies.go`). It fetches them one at a
time with `messages.get` in full format (on the account's pace that
sync's fetches share, which [Synchronized mail](#synchronized-mail)
describes: about 80 messages a minute), fetches a text part Gmail sends
by `attachmentId` on its own, and saves the message. [`messagecontent`'s
README](internal/mail/messagecontent/README.md) says how. A message
Gmail no longer has (404 or 410), whose answer passes
`fullResponseBytes` (`internal/mail/provider/google/content.go`), which
Gmail refuses (a 4xx other than 401, 403, 408, or 429), whose answer
does not decode or has no value, or with over `messagecontent.MaxParts`
parts records `body_failed_at`, logs `message body fetch failed` with
its `message_id`, and the step goes on; one synchronization deleted
meanwhile is passed over. Any other error, e.g. Gmail's rate limits or a
5xx past their retries, a network failure, or the store or database
down, concerns the whole account: it ends the run, logged as
`message body fetch failed` with the `account_id`, without retries, and
the next minute starts another. A per-message problem that shows only as
such an error, e.g. a 5xx one message alone causes, would end every run
at that message; amplop accepts that unlikely case. An account that
needs a reconnect, has a deactivated member, is gone, or has a token no
key opens ends the run quietly, as the sync records why.

How much one run fetches at most is `maxBodyBatches`
(`internal/mail/mailjobs/messagecontent_bodies.go`). A mailbox with
10,000 messages in the window has its list after about 42 minutes and
its bodies about 2 hours later.

The worker registers both workflows and the schedule only with the Google
settings, as for the [account removal](#account-removal); without them it
deletes the schedule an earlier start saved.

### Search index

Meilisearch holds a copy of members' mail for search, and three kinds of
job on the queue `amplop.search` keep it in step with PostgreSQL;
[`search`'s README](internal/mail/search/README.md) says how.
`amplop.search-indexing` brings the messages a write changed up to date,
`amplop.search-account-removal` removes a disconnected account's, and
`amplop.search-member-rebuild` makes one member's whole index what
PostgreSQL and the stored text hold. The queue runs one of a member's runs
at a time; a limit changed at runtime lasts only until a worker's next
start, unlike the other queues' limits.

A step that fails, e.g. while Meilisearch is down, is retried as
`SearchRetries` says (`mailjobs.DefaultWaits`) while the member's later
runs wait behind it. A run that gives up logs `search indexing failed`,
`search account removal failed`, or `search member rebuild failed`, each
with the `user_id`, and is not run again: what it did not write stays out
of date in the index until those messages change again or the index is
rebuilt. A removed account's messages change no more, so only a rebuild
removes them.

Every member's index is rebuilt nightly, at the time `searchRebuildCron`
gives (`internal/mail/mailjobs/search.go`), by the schedule
`amplop.search-rebuild.nightly`, when a worker is running then. amplop
asks for no run of a night the worker was down; after a machine slept
through one or more nights with amplop running, one rebuild usually
starts as it wakes. An operator asks for a rebuild at once with the
command below, which needs only the database settings and a running
worker, waits for the rebuild, and prints what it did. Search keeps
working meanwhile. The nightly run is the workflow
`amplop.search-rebuild-schedule`, and the command's
`amplop.search-rebuild`, on a queue of the same name. Each runs one
member's `amplop.search-member-rebuild` after another. A rebuild of
every member that fails logs `search rebuild failed` with the `user_ids`
of the members whose rebuild failed, or with `err`, the reason why it
gave up before it queued every member.

```sh
set -a; . ./.env; set +a
go -C backend run ./cmd/amplop rebuild-search
```

The index needs a rebuild after it was lost or replaced, e.g. by a new,
empty Meilisearch, after a database is restored from a backup, when a
release changed what it holds, and once on a database that held mail
before search was indexed.
The nightly rebuild does it after an upgrade, by then with no old copy left that writes its own settings; with several copies, replacing them all before it is the operator's to do.

### Inspecting workflows

DBOS keeps each run in `dbos.workflow_status` and each finished step's
result in `dbos.operation_outputs`. Two [cleanups](#scheduled-cleanup)
delete a run, with its steps: one that succeeded after `succeededKept`,
and one that failed (`ERROR`, `CANCELLED`, or
`MAX_RECOVERY_ATTEMPTS_EXCEEDED`) after `failedKept`, which is much longer
(`internal/infra/dbosutil/workflowruns.go`). Nearly every run succeeds and
is rarely looked at again, while a failure may be looked into days later.
Runs that have not finished are never deleted, however old. In `psql`,
recent cleanup runs, each named by the schedule that started it:

```sql
SELECT workflow_uuid, schedule_name, status, executor_id, to_timestamp(created_at / 1000) AS created
FROM dbos.workflow_status
WHERE name = 'amplop.cleanup'
ORDER BY created_at DESC
LIMIT 10;
```

`status` is `SUCCESS`, `ERROR`, `PENDING` (running, or waiting for its
worker to start again), `ENQUEUED`, `DELAYED` (enqueued with a delay that
has not passed), `CANCELLED`, or `MAX_RECOVERY_ATTEMPTS_EXCEEDED`. A run's
steps:

```sql
SELECT function_id, function_name,
       CASE WHEN serialization = 'portable_json' THEN output
            ELSE convert_from(decode(output, 'base64'), 'UTF8') END AS output, error
FROM dbos.operation_outputs
WHERE workflow_uuid = '<workflow_uuid>'
ORDER BY function_id;
```

DBOS stores an output as base64 of its JSON, hence the decode, e.g.
`{"Deleted":3,"More":false}` for a cleanup step. Password reset's two
jobs, the recovery notice, the system email change notice, and the restore
notice are saved as plain JSON (`serialization` is `portable_json`), so a
failed step's `error` reads as JSON with the reason in `message`; another
job's `error` is its text, or base64 when the error is DBOS's own.

## Container image

From the repository root, `make image` builds the `amplop:local` image
from `docker/Dockerfile`; `IMAGE=name:tag` picks another name. Nothing is
pushed to a registry; `make push-image` builds the image for amd64 and
arm64 and pushes it, as `scripts/build-image.sh` says. The image holds the
binary, with the web app built in, on distroless's `static` base: no shell,
no package manager, and the `nonroot` user (65532). It sets
`GIN_MODE=release` and `AMPLOP_HTTP_ADDR=0.0.0.0:8080`, since a container's
loopback is unreachable from other containers. Containers on the same
Docker network can then reach it, and the host's network only if the port
is published.
To publish it for a proxy on the same host, bind loopback, e.g.
`-p 127.0.0.1:8080:8080`: a bare `-p 8080:8080` listens on every host
interface, and Docker's rules bypass host firewalls such as ufw. Its
entry point is `amplop` and its default command `start`, so it runs
`amplop start`; `docker run amplop:local migrate` runs a migration, and
`docker run -e AMPLOP_ROLE=worker amplop:local` a copy in the role
`worker`. Mount the [content folder](#message-content-folder) all copies
share in each container: without a mount, a copy keeps mail in its
container's own disk, where no other copy finds it.

The base images are pinned by version and digest; the `Dockerfile` says
how to update one. `make image` caches downloaded Go modules and pnpm
packages between runs, and reuses the cached web build when only `backend/`
changed; `make push-image` caches nothing.

### Run this checkout's image

The build needs Docker's buildx plugin (`docker buildx version`) and more than 2 GB of memory.
To run the image with this checkout's `docker/compose.yaml`, from the
repository root:

```sh
make image
cd docker
cp example.env .env && chmod 600 .env   # then fill it in
echo 'AMPLOP_IMAGE=amplop:local' >> .env
docker compose up -d --wait
```

Use a machine that runs no other amplop: a release's Compose file has the same project name, `amplop`.

To run newer code later, keep `.env`, which the `cp` above would empty, and run in `docker/`:

```sh
make -C .. image
docker compose up -d --wait
```

Until the first release this is a trial: newer code, and the first release, need an empty database.
So first delete the database and the mail with `docker compose down -v`, and fill in `AMPLOP_SETUP_TOKEN` again if you emptied it, as the new database has no administrator.
Until the first release the guide's address in `compose.yaml` does not exist: read [docker/README.md](../docker/README.md).

The [self-hosting guide](../docker/README.md) runs a release's image on a server; the commands above run this one.

### Build caches

`make image` keeps downloaded Go modules, compiled packages, and web packages
in Docker's build cache, so a second build takes seconds. `docker build
--no-cache` builds without them but keeps them. To delete amplop's
caches:

```sh
docker buildx prune --filter type=exec.cachemount --filter 'description~=amplop-(gomod|gobuild|pnpm)'
```

## The web app

A copy that answers the API also serves the built web app on every path outside `/api`, so the
page and the API share one origin and one version. During development
Vite serves the page instead (`make dev`), and a `go build` or `go run`
from a fresh checkout includes no web app: `amplop start` logs
`this build has no web app; paths outside /api answer 404` and does
exactly that. To build one binary with the web app inside, from the
repository root:

```sh
make backend-build
```

It builds the web app, copies `web/dist/client` into
`backend/internal/infra/webapp/dist`, and writes `backend/bin/amplop`. Go
embeds that folder when it compiles, so rebuild after any web change. Only
the folder's `.gitkeep` is committed. The copy stays after the build, so
later `go build`, `go run`, and Air also include it until you empty the
folder:

```sh
find backend/internal/infra/webapp/dist -mindepth 1 ! -path backend/internal/infra/webapp/dist/.gitkeep -delete
```

For a GET or HEAD outside `/api`:

- A built file's exact path sends it, e.g. `/assets/index-BrBO-kCw.js`.
  Files under `/assets/` have hashed names and get
  `Cache-Control: public, max-age=31536000, immutable`; other files, and
  the shell, get `no-cache` and an `ETag` so the browser rechecks them.
  A `Range` header is ignored.
- Any other path gets `_shell.html` with 200, e.g. `/security`, and the
  browser renders the route.
- A path under `/assets/`, a path with a file extension, e.g.
  `/missing.png`, and a path with a segment starting with `.` get the
  API's Problem Details 404 (see Errors) instead: a browser that asks for
  a script never receives the page.

Other methods outside `/api` get a 405 with `Allow: GET, HEAD`, after the
same cross-origin check as the API: a write without `Origin` or
`Sec-Fetch-Site` gets its 403 first. `/api` and every path under `/api/`
belong to the API, so `/api/v1/x` is an API 404, not the shell. There are
no directory listings, and only the files in the build can be sent.

### Security headers

Every response from amplop's handlers, the API's and the web app's,
carries `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
and `X-Frame-Options: DENY`. The web app's files and shell also carry this
`Content-Security-Policy`:

```text
default-src 'self'; script-src 'self' <shell hashes>; object-src 'none';
base-uri 'none'; form-action 'self'; frame-ancestors 'none'
```

Pages load only amplop's own files and call only its own API. No `<style>`
element or `style` attribute in the HTML applies; styles set from script,
e.g. React's `style` props, still do. The build's shell has inline
scripts, and their text changes with every build, so `amplop start` reads the
embedded shell at startup and allows each one by its SHA-256 hash; no
other inline script runs. Nothing in the policy names a part of the web
app's code: whatever the build's shell holds is allowed, and the web app
keeps to the rest. A message body is the exception to `DENY`: the web
app frames it, so it sends `SAMEORIGIN` and a policy of its own (see
[`messagecontent`'s README](internal/mail/messagecontent/README.md#a-strangers-html)).
The page a copy that is not ready sends has a policy of its own too,
which allows its one script by hash (`internal/infra/httpapi/updating.go`).
Other API responses get none; Huma's docs page at `/api/v0/docs` sets its
own, since it loads scripts from unpkg.com. HTTPS-only (HSTS) is the
proxy's header, because Go itself serves plain HTTP. `web/AGENTS.md`,
"Under the Content-Security-Policy", lists what the policy means for web
code.

## API contract

GET, HEAD, and OPTIONS must not perform user actions, such as changing mail.
Session checks may refresh activity timestamps.
Cross-site protection always allows these methods; use write methods for actions.

Access checks run as Huma group middleware, which runs on every operation
of its group. Register an operation on the group of its access level:
`Public()` for public operations, `Member()` for the session of anyone who
may use amplop now, or `Admin()` for administrators. `Session()`, between
the first two, also takes a session that maintenance keeps out: only Get
Current Session and Sign Out are on it, and such a session gets a 403
`session-on-hold` everywhere above it. The group gives the operation its level
(`access.Public` and the others, in `internal/util/access`) and, beyond
`Public`, the session cookie's security requirement. The kit asks identity's
checker whether the session may call the operation; each request's context
then holds the caller, the member's and the session's IDs, which `CallerFrom`
reads, and identity's checked session, which identity's own handlers read.

Every answer is `Cache-Control: no-store`, except the web app's files,
which set their own; `httpapi`'s `nostore.go` sets it and adds it to the
contract. This does not prevent storing the session cookie or clear the web
app's TanStack Query cache.

Write requests must include `Sec-Fetch-Site` or `Origin`. Modern browsers
send these headers. For manual requests to the local API, send
`Origin: http://127.0.0.1:8080`. Proxies must preserve these headers and
the original `Host`. Missing source headers receive a 403.

The server uses Go's [CrossOriginProtection](https://pkg.go.dev/net/http#CrossOriginProtection)
for Fetch Metadata and Origin checks, including setup and sign-in. It adds
the missing-header rejection above; Go alone permits requests without both
headers. There is no CSRF token or configured cross-origin exception. Keep the
web app and API on the same origin, including the scheme, host, and port.

A browser request also says what it loads the answer as, in
`Sec-Fetch-Dest`. `withFetchDest` answers only the web app's `fetch()`
calls (`empty`), and only a page load (`document`) for an operation
tagged Redirects; anything else, e.g. an `<img>` naming an API path, gets
a 403 `fetch-destination-refused` before the session check. An
operation a browser loads another way lists its destinations under the
`FetchDestKey` metadata, e.g. `iframe` for a message body. A request
without the header, e.g. from curl, passes. The message view frames
mail on amplop's origin, so an image in a message naming an API address,
which the sanitizer keeps only as an absolute URL once the member loads
remote content, would otherwise send that GET with the member's cookie;
a GET still changes nothing.

Operation IDs use camelCase. Schema names come from Go type names, e.g.
`ResponseHealthStatus`, and become the generated client's type names, so
renaming a payload type is a breaking change.

Huma's operation metadata and Go response types define the API contract.
Each operation's response helper calls `api.ProblemResponses(statuses...)`
for the statuses its handler answers, then sets their descriptions and
examples. Pass that map as `Responses` when registering the operation. A
status sent from outside the handler, e.g. by a middleware or by Huma
while it reads the request, is a row in `sharedProblems`, which lists it
on every operation its rule matches. The API overview explains errors,
shows a field-error example, and lists every problem type in a table that
`registerProblemTypes` builds from the operations' examples and
`sharedProblems`.

The API base path is `/api/v0`; operation paths such as `/health` are
relative to it. The OpenAPI document advertises this relative base, so it
works on whatever host serves it. Locally, that is `http://127.0.0.1:8080`.
View its documentation at `http://127.0.0.1:8080/api/v0/docs` and its OpenAPI
document at `http://127.0.0.1:8080/api/v0/openapi.json`.

The committed copy of that document is `api/generated/openapi.json`. After
changing an operation, regenerate it from `backend` without starting the
server:

```sh
go run ./cmd/amplop export-openapi ../api/generated/openapi.json
```

## Errors

Handlers map known service errors with `NewProblem`, or with `NewFailure`
for an expected 5xx failure, choosing safe public text and a stable type: an
explicitly mapped 503 can say why a service is not available. Unclassified
errors are returned as is and become a fixed 500 `internal-error`. One that
the request's own deadline caused becomes a 503 `service-busy` instead, which
is not the 503 `updating` of a copy that is not ready (for both see
[Timeouts and shutdown](#timeouts-and-shutdown)), and one that is the
cancellation of a request whose client left is logged at info level with
status 499, nginx's code, which a client rarely receives, e.g. one that
closed only its sending side. The error must be that cancellation alone:
joined with another failure, it stays a 500. [Logs and request
IDs](#logs-and-request-ids) says how each of these is logged. Huma status
helpers alone do not declare text safe for display.

The contract lists problem types in the `ProblemType` schema:
`registerProblemTypes` collects every type an operation shows in a response
example, plus the shared types the API overview's table covers. A type a
handler maps but no operation documents is missing from the list, so
document each mapped problem with an example. `Problem.type` is any URI
reference, so clients still accept a type the list lacks; its
`x-known-types` extension links the list.

Optional `errors` is a nonempty list of rejected inputs. Each entry has a
`location` and safe `message`, without `value`. Missing required fields have
precise locations, e.g. `body.items[3].name`, and "This field is required."
Numeric bounds, whole numbers, and string lengths receive correction text,
e.g. "Enter a whole number from 1 to 10." Simple fields with both limits get
a combined range; other fields keep the individual correction. Other Huma
input errors remain generic, because its original messages can include
rejected values. Explicit business mappings can also identify rejected inputs,
including on a 409. Public messages contain no raw technical causes.

Huma still validates request rules. `configureErrors` installs its error
model once before API construction, so runtime responses and the exported
OpenAPI schema describe the same public fields.

`configureValidation` sets Huma's message formatter, which marks two kinds
of message with private markers that never appear in public responses or
OpenAPI:

- Huma reports a missing property's parent location, so the formatter
  carries the schema's field name behind one marker, and
  `publicInputError` builds the precise location from it. This relies on
  Huma's required-property formatter arguments, covered by HTTP tests when
  upgrading.
- For numeric, length, and item limits, the formatter returns amplop's safe
  text behind the other marker, written from schema limits, never from
  submitted values. `publicInputError` keeps only marked text, or a fixed
  entry for the few messages Huma adds without formatting them, e.g.
  "expected integer"; any other message reads "Enter a valid value.",
  since Huma's own can include rejected values.

For known numeric and length failures, the response formatter follows the
operation's body schema to the rejected field. Ordinary object and array paths
can combine both limits, e.g. "Use 1 to 40 characters." Unsupported paths,
combined schemas, and extra numeric rules retain the individual correction.
Identical location/message pairs appear once, even when several rules fail.

Input failures retain their meanings: malformed requests use 400, body-read
timeouts 408, body limits 413, unsupported content types 415, and schema
violations 422. A 406 uses `not-acceptable`, title `Response format not
supported`, and detail `Ask for a JSON response.` The current configuration
falls back to JSON for unsupported `Accept` values; it does not enable strict
response-format rejection.

Unknown routes (404) and unsupported methods (405, with an `Allow` header)
return the same Problem Details, never Gin's plain-text bodies. This
includes the web app's missing files and its other methods; see The web
app. A trailing slash is a different route: `/api/v0/health/` is a 404,
not a redirect.

## Timeouts and shutdown

Each request receives a context with a 10-second deadline. Database queries and
other calls using that context can stop when it expires. The deadline does not
forcibly stop handlers or undo completed writes. Returning the context's
deadline error from a handler, wrapped or not, after the deadline produces a
503 `service-busy` with `Retry-After`, the deadline in whole seconds. A
deadline error from inside a call while the request still has time stays an
unexpected 500. A handler that knows such an error as amplop's own time
running out, e.g. mail's `provider.ErrOwnStepOutOfTime`, answers the same 503
with `httpapi.ServiceBusy`. A write may have committed before the deadline, so
a 503 `service-busy` does not say it was not. A client that leaves cancels its request's
context; a copy's stop never does, as it waits for requests instead. Returning
that cancellation answers 499, logged at info level, as a client leaving is no
failure of amplop's; any other error while the client leaves stays an
unexpected 500. Once a conversation action or change, or a label change, turns
to the provider, it goes on to its end even if its client leaves, within the
request's deadline, with `provider.Detached`
([detached.go](internal/mail/provider/detached.go)).

A copy listens from its first step on, and one server answers for its whole run (`internal/server/serving.go`):

```mermaid
stateDiagram-v2
    state "not ready" as starting
    state "stopping, only with a stop delay" as stopping
    [*] --> starting: listens
    starting --> ready: updated and started
    ready --> stopping: a stop is asked for
    stopping --> [*]: the delay has passed
    ready --> [*]: a stop, no delay
    starting --> [*]: a stop, or the start fails
```

- **Not ready**: the web app's files are served, and every address under `/api` but the health check answers 503 `updating`, which says that the request was not handled, so any client may send it again (`internal/infra/httpapi/updating.go`).
  A page load of any address under `/api` but the two health checks', e.g. Google sending a member back, gets a page in the look of the web app's signed-out pages, which asks the ready check, says so when that takes long, and loads the address again once it says yes (`updating.html` and `updating.js` there).
  A copy in the role `worker` answers its two health checks, and 404 elsewhere, as when it is ready.
- **Ready**: the copy handles every request.
- **Stopping**: with `AMPLOP_STOP_DELAY` set, the copy goes on as before for that long after the stop is asked for, jobs included, but the ready check answers 503 `stopping`.
  A proxy that asks it meanwhile sends new requests to another copy before the port closes: [Upgrading several copies](../docker/README.md#upgrading-several-copies) says how long a delay that takes, and what else to raise with it.

A copy asked to stop before it is ready stops at once, also in the middle of an update, and exits with code 0: that is what it was asked.
It exits with an error only when DBOS may have left work running, or when a request still runs after `shutdownTimeout` (`internal/server/listen.go`).
When the database has gone silent during the update, neither answering nor refusing, the stop waits until pgx gives up on the connection, which comes before Compose kills the copy.
PostgreSQL undoes the file it was applying, and the next start goes on from there.
A copy asked to stop while its background work starts gives that start `Jobs.LaunchWait` (`internal/server/jobs.go`) to end, then shuts DBOS down, also when the database is away.
Once the update is done, also on a copy that is ready, a database that does not answer can keep a stop waiting for over a minute, while pgx waits for a connection it was checking ([#276](https://github.com/akhdanfadh/amplop/issues/276)).
Compose kills the copy before that (`stop_grace_period`, `docker/compose.yaml`), which is safe: unfinished work resumes at the next start.
An update that fails or is refused ends the copy with an error, as every failed start does.

Stop a copy with Ctrl+C or SIGTERM. After the stop delay, if it has one, it stops accepting connections,
closes those that have not sent a request, e.g. a browser's preconnect,
and gives in-flight requests up to `shutdownTimeout`
(`internal/server/listen.go`) to finish. A copy that runs jobs shuts
DBOS down at the same time, within `shutdownBudget`
(`internal/infra/dbosutil/dbosutil.go`), so its stop takes the longer of
the two, not both. It then closes the connections it keeps to Meilisearch,
its DBOS client, and its pool, and last lets go of the
[copy lock](#migrations) and of its
[name's lock](#which-worker-resumes-what), each within
`releaseTimeout` (`internal/infra/postgres/heldlocks.go`). A request
still running after the drain keeps the pool open until its deadline
(`requestTimeout`, `internal/infra/httpapi/timeout.go`), and some work
keeps its connection past it: a search, which runs up to
`searchRunMargin` (`internal/mail/mailapi/search.go`) past its request,
the removal of a TOTP or a sign-in attempt, which outlives a cancelled
request for up to `giveBackTimeout`
(`internal/infra/postgres/attemptstore/attemptstore.go`), and the count of
the clients guessing at one account, which outlives it for up to
`guessingTimeout` (`internal/identity/session/guessing.go`). So a stop can
take as long as the deadline, plus the longest of these overruns, plus
the release of both locks; Air and Compose wait for that before they kill
(`kill_delay` in `backend/.air.toml`, `stop_grace_period` in
`docker/compose.yaml`). A [stop
delay](../docker/README.md#upgrading-several-copies) comes on top. When
DBOS's shutdown leaves work running, the copy keeps the client, the pool,
and both locks until the process exits. The password
reset link, the password changed notice, the system email change notice, and
the restore notice are [background jobs](#background-work) saved in the
transaction that causes them, so stopping loses none; other email is sent
inside its request.

## Configuration

`amplop start` reads these environment variables, in every role:

| Variable | Default | Meaning |
|---|---|---|
| `AMPLOP_ROLE` | `all` | What the copy runs: `all`, `api`, or `worker`; see [Run the server](#run-the-server). Any other value stops startup. |
| `AMPLOP_HTTP_ADDR` | `127.0.0.1:8080`; the image sets `0.0.0.0:8080` | Address and port to listen on, e.g. `0.0.0.0:8080`, in every role; a copy in the role `worker` answers only its two health checks there. |
| `AMPLOP_STOP_DELAY` | empty, none | How long a ready copy serves on after a stop is asked for, while its ready check says no, so a proxy in front of several copies stops sending it requests first: a time with its unit, e.g. `15s`. Anything else, or less than zero, stops startup. A copy in the role `worker` ignores a valid one; see [Timeouts and shutdown](#timeouts-and-shutdown). |
| `AMPLOP_WORKER_NAME` | `worker` | The name a copy that runs jobs resumes unfinished work under, and amplop refuses a second copy under (see [Which worker resumes what](#which-worker-resumes-what)): letters, digits, `.`, `-`, or `_`, at most `maxWorkerName` (`internal/infra/config/config.go`). A copy in the role `api` ignores a valid name; a malformed one stops every role. |
| `AMPLOP_DATABASE_URL` | none, required | Where PostgreSQL is and who signs in, as a URL or keyword=value text, without a password, e.g. `postgres://amplop@127.0.0.1:5432/amplop?sslmode=disable`. It may hold only the keys `allowedKeys` lists (`internal/infra/postgres/postgres.go`): pgx's connection keys, its own, and pgxpool's `pool_*`. A `password` or `sslpassword`, any other key, or a name `Validate` (the same file) takes to hold a misplaced password, e.g. a PostgreSQL user's with a `:`, stops startup. |
| `AMPLOP_DATABASE_PASSWORD` | empty, pgx's own sources | That role's password, taken as it is, with no escaping. Empty leaves it to pgx: `PGPASSWORD`, then a password file (`passfile`, `PGPASSFILE`, or `~/.pgpass`), else none is sent, e.g. with a client certificate. A client key's passphrase goes in `PGSSLPASSWORD`. |
| `AMPLOP_DATABASE_ALLOW_UNSAFE_LOCALE` | empty | `true` or empty; any other value stops startup. It acts when the database is updated, by `migrate` or at a start; see [Migrations](#migrations). |
| `AMPLOP_PUBLIC_URL` | none, required | The address users open amplop at, e.g. `https://mail.example.com`; see Public URL below. Invalid values stop startup. |
| `AMPLOP_TRUSTED_PROXIES` | empty, trust none | Comma-separated proxy network ranges in CIDR notation. Invalid entries stop startup. |
| `AMPLOP_SETUP_TOKEN` | empty, setup unavailable | Operator-generated first-admin setup token. If nonempty, at least 32 Unicode code points. |
| `AMPLOP_ENCRYPTION_KEYS` | none, required | Keys that encrypt stored TOTP secrets, the backup codes shown during a two-factor enrollment, the system email password, and connected Gmail accounts' refresh tokens; see Encryption keys below. Invalid entries stop startup. So does a list without a key that stored secrets need. |
| `AMPLOP_LOST_KEY_IDS` | empty | The IDs, separated by commas, of encryption keys lost for good, which a start then does without; see Encryption keys below. Anything but IDs stops startup. |
| `AMPLOP_GOOGLE_CLIENT_ID` | empty, Gmail not offered | The Google OAuth client members connect Gmail accounts with, and the worker's [account removal](#account-removal), [send](#sending-a-message), and [sync](#synchronization) jobs use; without it the worker runs none of them and leaves them queued. Set it and the secret together, or neither. |
| `AMPLOP_GOOGLE_CLIENT_SECRET` | empty, Gmail not offered | That client's secret. Surrounding spaces are removed from both. |
| `AMPLOP_GOOGLE_BASE_URL` | empty, Google itself | For development, tests, and a measurement's stack (`measure/compose.yaml`) only: one server on this machine that answers for Google, e.g. `http://127.0.0.1:4000`; see [Google emulator](#google-emulator). Any other host, or no client, stops startup. |
| `AMPLOP_CONTENT_FOLDER` | `/var/lib/amplop/content` | The folder that holds message content; see [Message content folder](#message-content-folder). |
| `AMPLOP_MEILISEARCH_URL` | none, required | Where Meilisearch answers: `http` or `https`, a host, and an optional port, e.g. `http://127.0.0.1:7700`. The API [searches](internal/mail/search/README.md#a-search) it, and a search answers 503 while it is down; a copy that runs jobs applies the [search index](#search-index)'s settings and keeps the index in step. A copy starts without asking it. |
| `AMPLOP_MEILISEARCH_KEY` | none, required | Meilisearch's master key, which signs every request. |
| `GIN_MODE` | `debug`; the image sets `release` | Read by Gin itself. Use `release` for a deployed server; `debug` prints routes at startup. |

`export-openapi` reads none of them, so the committed document is the same on every
machine.

Every role reads every setting, so a value only one role uses still
stops each when it is unusable, e.g. a malformed `AMPLOP_WORKER_NAME`
stops a copy in the role `api`. A copy then takes its port, and only
after that opens the database, so a busy port stops it before anything
starts.

`AMPLOP_DATABASE_URL` holds no secret because the libraries that read it
print it, each hiding a password its own way, and those ways disagree.
A PostgreSQL setting goes in `options`, a space written `%20` in a URL,
e.g. `options=-c%20search_path%3Dmail`. Behind a pooler such as
PgBouncer, which refuses `options`, set it on the role instead, e.g.
`ALTER ROLE amplop SET search_path = mail`. A host that hands out one
full URL with the password inside needs a start script that splits it
into `AMPLOP_DATABASE_URL` and `AMPLOP_DATABASE_PASSWORD`.

In PostgreSQL's `pg_stat_activity`, a copy's own connections show as
`amplop` and its role, then, for a copy that runs jobs, its
`AMPLOP_WORKER_NAME`, e.g. `amplop api` or `amplop all worker`;
`migrate`'s, `record-restore`'s, `start-maintenance`'s, `end-maintenance`'s,
`recover-admin`'s, and `clear-limits`'s show as `amplop migrate`,
`amplop record-restore`, `amplop start-maintenance`,
`amplop end-maintenance`, `amplop recover-admin`, and
`amplop clear-limits`. A copy that updates the database at its start shows
as `amplop migrate` too, and so does the seeding tool's update. A copy's
DBOS client's connections show as the copy's own name and `dbos client`, e.g.
`amplop api dbos client` or `amplop all worker dbos client`, and its DBOS
worker's, in a copy that runs jobs, as the same and `dbos worker`, e.g.
`amplop all worker dbos worker`; `start-maintenance`'s, `end-maintenance`'s,
`recover-admin`'s, and `rebuild-search`'s show as
`amplop start-maintenance dbos client`, `amplop end-maintenance dbos client`,
`amplop recover-admin dbos client`, and
`amplop rebuild-search dbos client`. The connection that holds a copy's
[lock on its name](#which-worker-resumes-what) shows as `amplop name-lock`
and the name, e.g. `amplop name-lock worker`; the one that holds the
[copy lock](#migrations) shows as the copy's own. `AMPLOP_DATABASE_URL`
or `PGAPPNAME` setting `application_name` replaces each of these names.
PostgreSQL keeps only a name's first bytes (`NAMEDATALEN`, less one), so
long names that share their start may show under one name.

### Message content folder

The text of messages, attachments, and inline images are files in the
folder `AMPLOP_CONTENT_FOLDER` names; PostgreSQL keeps what describes
them. The path must be absolute: a relative one would be another folder
from each place amplop is started in. Make sets it for development, as
the `Makefile`'s `WITH_ENV` says. How the folder is laid out and written,
and what makes a file count as saved, is in the comments of
`internal/mail/messagecontent/folder`; the rows that name the content,
and when it is fetched again, are in
[`internal/mail/messagecontent/README.md`](internal/mail/messagecontent/README.md).

Of two servers run by hand on one machine, each with its own database,
one must set another folder than the default: the self-hosting guide,
[Message content](../docker/README.md#message-content), says why one
folder belongs to one database.

A copy in any role opens the folder when it starts (`folder.Open`), and
stops with an error that names the problem if it cannot create the folder
or write a file there. The previous release's file can't bring the site
back from that: the previous release opens the same folder and stops too,
until the folder is mended. When it belongs to another user, the step for
`permission denied` in the guide's
[Message content](../docker/README.md#message-content) mends it.

### Public URL

`AMPLOP_PUBLIC_URL` is the origin users open amplop at: `https`, a host name
or IP address, and an optional port, e.g. `https://mail.example.com`. Plain
`http` is accepted only for `localhost` and loopback addresses, e.g.
`http://localhost:5173` for the Vite dev server. A path other than `/`, a
query, a fragment, or user info stops startup. Host names use letters,
digits, and hyphens; amplop lowercases them and converts an internationalized
domain to its `xn--` form. The example value in `.env.example` is for
development; a deployed server needs its own `https` origin.

Links in amplop's emails start with this value. When moving to another domain,
keep the old one for 24 hours, until links sent before the move expire:
whoever holds it receives their secrets. The host is also the name amplop
gives mail servers in SMTP's `EHLO` greeting; an IP address is sent in
brackets, e.g. `[192.0.2.10]`.

### Encryption keys

`AMPLOP_ENCRYPTION_KEYS` is a comma-separated list of keys, e.g.
`<new key>,<old key>`. Each is 32 random bytes in standard base64, from
`openssl rand -base64 32`; never make one up. Startup fails, without
printing key material, if the list is empty or a key is malformed or
repeated, or if a stored secret needs a key that is not in it.

The first key encrypts new TOTP secrets, the copy of a two-factor
enrollment's backup codes that wait to be saved, a newly entered system
email password, and the refresh token of a newly connected or
reconnected Gmail account with AES-256-GCM. Every key can decrypt.
Each stored secret records its key's ID, which is made from the key
(`encryption.New`), so two keys never share one, and is bound to what it
belongs to: a TOTP secret and a backup-code copy to their user; the system
email password to its mail server host, port, and username; a refresh token
to its member and connected account. A ciphertext copied elsewhere does not
decrypt. Backup codes and account passwords use Argon2id hashes and do
not depend on these keys.

To rotate, generate a key, put it first, keep the old ones, and restart.
With several copies, restart them all twice: first with the new key last in
the list, then with it first. A copy still on the old list could otherwise
not open what a restarted one encrypts (Kubernetes rotates its keys the same
way, https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/#rotating-a-decryption-key).
Existing secrets are not re-encrypted; each keeps its original key until
that factor is removed and enrolled again, and the system email password
keeps its key until an administrator saves a new password, or
`recover-admin --remove-system-email` removes the settings, and the job that
[tells of a save](#system-email-change-notice) has ended, and a refresh
token until its account is reconnected or connected again. A disconnected
account's token keeps its key while it waits for the [account
removal](#account-removal) job; under a key named as lost, the job drops it
without revoking. Each start opens every stored secret that amplop would
still use, so not an expired setup, nor the token of an account that needs a
reconnect, which only a disconnect still tries (`checkSecrets` in
`internal/server/run.go`), and logs a line `stored secrets opened` for each
key: its position in the list, its ID, and what it opened. Remove an old key
only when that line says `secrets=none` and no warning names its ID. A
database backup made before still needs the key.

Back up the key list separately from database backups, so one stolen backup
does not contain both the encrypted secrets and their keys, and so the keys
survive losing the database host. A database restore needs every key its
rows use. To find the key an error names among saved ones, print a key's ID:
run `openssl base64 -d -A | openssl dgst -sha256 -r | cut -c1-16`, paste the
key, and press Enter, then Ctrl+D.

If a key is lost for good, name its ID in `AMPLOP_LOST_KEY_IDS`, as the
error says, and amplop starts without what it encrypted. Each start then
warns of what it cannot open, and says when the ID can go from the setting.

Authenticator codes for its users then fail with HTTP 500. Unused backup
codes still sign in, and each works once. A member needs two: one to sign
in, and one to turn two-factor off before setting it up again. An
administrator with fewer than two uses [administrator
recovery](../docker/README.md#administrator-recovery). A deactivated
member's secrets stay. The warning can't say who is affected, so tell
everyone.

The system email password is unreadable too. The start marks the settings
as untested, which pauses registration, and every send fails, e.g. a
password reset link, until an administrator enters the password again and
saves. A test message that passes then resumes registration. If the key is
found and added back, that test message alone is enough. A test message
sent before either answers HTTP 500, which the web app shows as a lost
result.

First get one administrator in, with a backup code or with administrator
recovery: they save the system email password and send a test message, so
the notices of what follows can go out.

A lost key also makes the Gmail refresh tokens it sealed unreadable: Gmail
work for those accounts fails with `connectedaccount.ErrTokenUnreadable`
until each member reconnects the account, which seals a new token with the
first key. Listing accounts opens each token to tell (`token-unreadable`), so
the Connected accounts page marks such an account and offers Reconnect,
and sending refuses it. Nothing is saved about it, since the key may be
found again: restoring the key makes the accounts usable again at the next
read.

If a lost key is found, add it to the end of the list and remove its ID
from `AMPLOP_LOST_KEY_IDS`. While the ID stays there, amplop starts even if
the key is missing again.

### Google emulator

`docker/compose.dev.yaml` runs a Google emulator, so connecting Gmail works
without a Google project: [emulate](https://github.com/vercel-labs/emulate)'s
Google OAuth and Gmail API, version 0.13.0, with seeded mailboxes. Its
image is built from `google-emulator/` in the repository with pnpm, since
emulate publishes only an npm package. `.env.example` sets
`AMPLOP_GOOGLE_BASE_URL=http://127.0.0.1:4000` and the development client
the emulator registers, `amplop-dev.apps.googleusercontent.com`, fixed in
`google-emulator/emulate.config.mjs` so a real client secret in `.env`
never reaches the emulator. `AMPLOP_GOOGLE_EMULATOR_PORT` moves it to
another port; Compose gives the emulator `AMPLOP_GOOGLE_BASE_URL` as its
own address, the ID tokens' issuer, so the two agree.

`AMPLOP_GOOGLE_BASE_URL` makes that one server answer for Google's sign-in
and Gmail hosts, at the emulator's paths: `/o/oauth2/v2/auth`,
`/oauth2/token`, `/oauth2/revoke`, and `/gmail/v1/`. It accepts only
`localhost` or a loopback address, `http` or `https`, and refuses to start
otherwise, or when no client is set: amplop sends that server members'
authorization codes and refresh tokens, so a setting copied from a
development `.env` cannot send them to another machine. For the same
reason, while it is set, the client that carries them connects only to
addresses on this machine, whatever `localhost` resolves to, and ignores
proxy settings; with or without it, that client follows no redirects. A
deployed server leaves it empty. To turn Gmail off, empty all three Google
settings.

The consent page lists the seeded accounts; choosing one agrees to every
permission asked. `google-emulator/emulate.config.mjs` holds the seed:

| Account | Mailbox |
|---|---|
| `alex@example.com` | three messages in two threads, a `Receipts` label |
| `blair@example.com` | four messages, a `Work` label and `Work/Projects` under it |
| `casey@example.com` | one message |
| `unverified@example.com` | empty; its ID token says the address is not verified |
| `testuser@gmail.com` | emulate's own: a few messages and a draft |

A measurement's stack runs it with a seed of its own,
`measure/emulate.config.mjs` ([Measuring amplop](../measure/README.md)).

The emulator keeps everything in memory. Restarting it, e.g. with
`make services-stop` and `make services-start`, empties the mailboxes
back to the seed and refuses every refresh token handed out before.
Each account keeps its Google ID (`sub`) across restarts.

A patch in `google-emulator/patches/`, which pnpm applies on install,
changes emulate where amplop needs Gmail's behavior: it adds
`users.getProfile`, keeps history IDs within 64 bits, as Gmail's are and
as the Go client decodes them, lets a seed fix an account's `sub`,
refuses a code exchanged by another client or with another redirect URI
than its authorization request's, returns a sent message's other headers,
e.g. `X-Amplop-Message-Id`, matches `metadataHeaders` in any case,
refuses a label name as Gmail does: a taken one, in any case, with 409,
and one Gmail keeps or longer than 225 characters with 400 "Invalid
label name", after collapsing its white space, sends a long text body by
`attachmentId`, in the sender's bytes and charset, and keeps a text body's
`Content-Type`. The install fails if the patch no longer applies, e.g.
after a version change; `google-emulator/pnpm-workspace.yaml` says how to
change it. Unpatched, emulate puts a sent message in the `threadId` it is
given, and without one threads it by `In-Reply-To` and `References`
alone, where Gmail starts a new thread.

Where it still differs from Google, a test that needs Google's behavior
uses a small `httptest` stub instead:

- A person cannot refuse or untick a permission on its consent page.
- Its revocation endpoint answers 200 for any token, where Google
  answers 400 `invalid_token` for one it does not know.
- `history.list` never answers 404 for an old history ID, and nothing
  returns quota errors; a test sends that 404 with `Answer` and a quota
  error with `Refuse`, below. A deletion reaches history only by
  deleting a message for good, which needs a wider scope than amplop's.
- A history record of a message left with no label carries
  `labelIds: []`, where Gmail leaves the field out, so the connector's
  reread of such a message is never reached through the emulator.
- Its snippets carry no HTML escaping unless a seed sets one.
- Only a message seeded with its raw form keeps a text body's
  `Content-Type`, and sends a long one by `attachmentId`; the size it
  starts at is amplop's pick, since Gmail documents none. That part's ID
  is the same in every message, e.g. `long-text-html`.
- It rebuilds a message's structure: the text bodies first, then every
  file, under `multipart/mixed`. It never sends `multipart/related`.
- `messages.send` keeps the `Message-ID` a client sets, where Gmail
  replaces it with its own (tested 2026-11-09), and it never times out
  or drops a send by itself, so the [send job](#sending-a-message)'s
  answers and its check are tested with stubs too. A test can make the
  emulator's answer go missing with `Hold`, below.
- It ignores `access_type` and `prompt` and always returns a refresh
  token.
- It takes a label name over 255 bytes, which Gmail fails with a 500;
  amplop refuses one before calling.
- It ignores `fields` and answers whole resources, so no test catches a
  field list that leaves out what amplop reads, e.g. history's
  `labelIds`.
- A failed PKCE check leaves the code usable, and posting the consent
  form directly redirects to any `redirect_uri`; only the consent page
  checks it.
- An empty mailbox's history ID is `0`, every ID token carries an `hd`
  claim from the address's domain, and every response allows any origin.

Go tests start an emulator of their own with `googleemulator.Start` and
the test's seed. A test program runs one container of the image, built
from the same Dockerfile with no name, unlike Compose's
`amplop-google-emulator:local`, and started by the program's first
`Start`. The container runs `google-emulator/control.mjs` instead of the image's entrypoint: a small
server that starts and stops one emulator per test inside the container
and passes each request to the emulator it names. Testcontainers' reaper
removes the container when the `go test` command ends, so under
`go test ./...` it outlives its program; with the reaper turned off
(`TESTCONTAINERS_RYUK_DISABLED`), the container keeps running until
removed by hand. Each `Start` also runs a proxy on this machine in front
of its emulator; the proxy's address is the emulator's base URL and its
ID tokens' issuer. Every emulator in a program signs its ID tokens with
the same key, which amplop never checks: the token comes straight from
Google's token endpoint.

`Emulator.Hold` forces a failure at Gmail's edge through that proxy: it
holds the reply to the next request with a given method and path, after
the emulator has acted on it. `Accepted` waits until the reply is held,
`Release` sends it on, and `Drop` closes the client's connection instead,
as when Gmail sent a message and its answer never reached amplop.
`Answer` sends an empty reply with a status the test chooses in its place,
e.g. the 404 that `history.list` gives for history Gmail no longer keeps.
`Refuse` sends Gmail's error with a status and a reason in its place.
A reply still held when the test ends is dropped.

The first `Start` in a run builds the image, never taking an existing
image as found, so a test cannot run a stale emulator. Docker answers
from its cache unless `google-emulator/` changed or the image was pruned:
having no name, it counts as unused, and `docker images` lists it only
with `-a`. The first build needs network access for the npm registry.

## Reverse proxies

`AMPLOP_TRUSTED_PROXIES` controls which peers may supply a forwarded client
address for sign-in and setup throttling, for the request limit on public
writes, for the address saved with each new session, and for the client a
[log line](#logs-and-request-ids) names. Empty ignores forwarded addresses and
uses the connection's address; behind a proxy, every session then shows the
proxy's address, and all clients share one request limit, so one busy client
can block everyone's sign-in. Trust only the proxy's address ranges; trusting
all addresses lets a caller forge their throttling address and the sign-in
address shown in the session list.
A proxy that connects to Go from a link-local IPv6 address (`fe80::...`)
cannot be trusted: such an address is unique only on its own link. A proxy
given a name such as `server.local` can connect that way. Let the two
connect over other addresses of both hosts, e.g. their IPv4 ones.

For one nginx proxy on the same host as Go, keep Go on `127.0.0.1:8080` and
set `AMPLOP_TRUSTED_PROXIES=127.0.0.1/32`. Go serves the web app too (see
The web app), so nginx forwards every path. Adapt the domain and
certificate paths in this HTTPS server block:

```nginx
server {
    listen 443 ssl;
    server_name amplop.example.com;
    ssl_certificate /path/to/fullchain.pem;
    ssl_certificate_key /path/to/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-For $remote_addr;
    }
}
```

The example overwrites `X-Forwarded-For` with nginx's client address and
preserves the browser's Host, including its port. nginx forwards `Origin`
and `Sec-Fetch-Site` unchanged. Its [proxy header documentation](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_set_header)
explains the Host override. Keep the Go listener inaccessible to remote
clients. A container proxy has a different connection address; trust its
actual range rather than copying the loopback range. With
`docker/compose.yaml`, [Using your own proxy](../docker/README.md#using-your-own-proxy-instead-of-caddy)
gives the address to trust.

## Email addresses

Every address of amplop's own goes through `emailaddress.Parse`: setup,
sign-in, `recover-admin`, registration, the system email From address, each
system email's recipient, and a connected Gmail account's email from Google.
It trims surrounding spaces and tabs, accepts one bare address of at most
254 octets in UTF-8 (RFC 5321's limit) without hidden characters, and
lowercases the letters A to Z, local part included; other letters keep their
case. Hidden characters are controls, invisible formatting such as a
zero-width space or a right-to-left override, other characters Unicode
draws as nothing, such as a variation selector or a Hangul filler, and
Unicode spaces and separators. Anything else
is `emailaddress.ErrInvalid`, which handlers answer with a 422 on the field;
Huma accepts hidden characters, so for those the service's 422 is the one a
client sees. Saved addresses are compared
exactly, and the `users` and `connected_accounts` tables refuse an email
with an uppercase ASCII letter. New code that takes an address calls
`Parse` in its service.

The recipients of a member's own mail go through `emailaddress.ParseRecipient`
instead: the same rule and trimming, but every letter keeps its case, since
the recipient's server may treat the local part's case as meaningful
(RFC 5321) and amplop only sends to them.

The cost of lowercasing: a mail server that treats the local part's case
as meaningful is not supported for amplop's own addresses. Connected Gmail
accounts are lowercased too, since Gmail ignores an address's case;
recipients are not.

## Gmail accounts

A member connects Gmail accounts with Google's consent page
(`connectedaccount`). Only an instance with a Google client offers it:
`AMPLOP_GOOGLE_CLIENT_ID` and `AMPLOP_GOOGLE_CLIENT_SECRET`, which the deploy
guide's [Connecting Gmail](../docker/README.md#connecting-gmail) section
shows how to create. Without them, `connectedaccount.Service.Offers`
answers false, and `GET /api/v0/connected-accounts/providers` answers
`{"offered": []}` instead of `["gmail"]`. The operations the contract marks
with 409 `gmail-not-configured` answer it before saving anything, since no
worker would sync or send and no request could reach Gmail: the two starts
below, Sync Account Now, the sends, and the conversation and label changes.
A copy in the role `api` calls Gmail itself for those changes, taking
access tokens as the worker does. In development the [Google
emulator](#google-emulator) stands in for Google.

### Connected accounts

`connected_accounts` keeps each account's owner, `email`, Google's `sub`
(`oauth_subject`), and its refresh token, sealed with
`AMPLOP_ENCRYPTION_KEYS` and bound to the user and the account, as
[Encryption keys](#encryption-keys) describes. A member connects a Google
account once; two members may each connect it.

`GET /api/v0/connected-accounts` lists the member's own accounts, oldest
first: `id`, `provider` (`gmail`), `email`, `needsReconnectSince`, null
while Google accepts the token, `status`, `createdAt`, `name`, `color`,
and `sync`. `name` is what the member calls the account, null until they
set one with `PATCH /api/v0/connected-accounts/{id}`, which refuses more
than `connectedaccount.MaxNameLength` characters as sent, or a line
break or other control character (422 on `body.name`), trims white
space, and clears the name when nothing is left. `color` is the
account's mark in the web app, 1 to 8, given at connect: the lowest the
member's other accounts use least, so a disconnected account's colour
goes to the next and a ninth account starts the eight again. `status` is
`needs-reconnect` once Google refused the token, `token-unreadable` when
no configured key opens it, and `usable` otherwise; `Service.List` opens
each token for it, saving nothing, so restoring a lost key makes an
account usable again (see [Encryption keys](#encryption-keys)). `sync` is
where the account's [sync](#synchronization) stands: `status`,
`messagesSoFar` while running, `lastSyncedAt`, `failure`, and `failedAt`.
`allowedActions` is what the member can ask of the account now
(`connectedaccount.Account.AllowedActions`), so a client offers only
that: `sync` while Google accepts the token, `send` and `change-mail`
(its conversations and [labels](internal/mail/label/README.md)) while
`status` is `usable`, `reconnect`, and `rename` and `disconnect` always;
without a Google client, none of `sync`, `send`, `change-mail`, or
`reconnect`. The handler composes `connectedaccount`'s list with
`mailsync`'s reports, since `mailsync` depends on `connectedaccount`; an
account disconnected between the two reads is left out. `syncStopped` is
true when no run of `amplop.sync.minutely` succeeded within
`mailsync.StoppedAfter`, which the server asks DBOS
(`mailjobs.Client.SyncScheduleSucceeded`): no worker runs, a worker runs
without the Google settings, or its runs fail. Google's `sub` stays on
the server. Another member's account is answered as not found
everywhere, 404 `connected-account-not-found`, like a missing one.

### Connecting

1. `POST /api/v0/connected-accounts/google` starts a new connection, and
   `POST /api/v0/connected-accounts/{id}/reconnect` one that replaces
   that account's token. Each saves a state in
   `transient.connect_states` and answers `{"url"}`, Google's consent
   page, which the web app opens in the same tab. The state is single
   use, bound to the member and the session, expires after
   `connectedaccount.StateLifetime`, and holds the PKCE verifier. A
   member may have `connectedaccount.MaxUnfinishedStarts` unfinished
   starts: one more answers 429 `connect-throttled` with `Retry-After`,
   the wait until the oldest expires. A finished flow frees its place at
   once, so only abandoned ones count.
2. Google sends the browser to `GET /api/v0/connected-accounts/google/callback`
   with the state and a code, or an error. The operation is public to the
   access check and checks the session itself, so every outcome, a
   missing session included, is a 303 to the web app's
   `/connected-accounts?outcome=<outcome>`, never a Problem Details body.
   Only a client that left gets none, when its leaving or a failure of
   amplop's own ended the flow: its request ends as 499 or 500.
   The session cookie arrives because it is `SameSite=Lax` and Google's
   redirect is a top-level GET, which `withCrossOrigin` lets through.
   Without a Google client, e.g. one removed while a member was at
   Google, it answers `failed` and leaves the state, which the flow never
   used, to expire.
3. `connectedaccount.Service.Finish` deletes the state before any
   check, so it is used up whatever follows; trades the code with the
   verifier; checks the refresh token, the granted Gmail scope, and the
   ID token's verified email; calls Gmail's `users.getProfile`, whose
   mailbox must be the ID token's email; and saves the account, with its
   sync state and its first [sync](#synchronization), or replaces the reconnected
   account's token.

The outcomes, the contract's `ConnectOutcome`, are `connected` (a
reconnect included), `cancelled`, `gmail-not-granted`,
`email-not-verified`, `no-gmail` (Gmail's 400 `failedPrecondition`, "Mail
service not enabled", e.g. for a Workspace account without Gmail),
`already-connected`, `different-account` (a reconnect to another Google
account), `expired` (a state unknown, used, expired, or from another
session, or maintenance started meanwhile), and `failed`. A `failed`
outcome logs `gmail connect failed`, but for a missing Google client, at
the level the same failure has elsewhere, with an error holding no code,
token, or query string; the request log records only the path. The
callback operation's tag, `Redirects`, keeps it out of the web app's
generated client: a call from the page would use up a state.

### Disconnecting

`DELETE /api/v0/connected-accounts/{id}` answers 200 with the deleted
account. In one transaction it deletes the account, and with it the
account's connect states and everything synchronized for it, and saves the
job that deletes the account's stored content ([Content
deletion](#content-deletion)). In the same transaction it moves the refresh
token to `account_removals` and saves the [account
removal](#account-removal) job, unless Google had refused the token and no
key opens it. Jobs already running for the account stop when
`connectedaccount.Service.Token` finds it gone.

### Synchronized mail

`mailsync` keeps a copy of each connected account's recent mail metadata
and mailboxes; the provider stays authoritative. A
[sync](#synchronization) copies an account when it is connected, and
polls keep the copy current. The
model follows JMAP Mail (RFC 8621), which covers both folders and Gmail
labels, so the features that read mail never see Gmail's own encoding.
Four tables hold it, each deleted with its account:

- `mailboxes`: an account's Gmail labels, or later its folders, with the
  provider's ID, its own name and the provider's ID of the mailbox it
  nests under (`provider_parent_id`; the Gmail connector stores a label
  `Work/Projects` as `Projects` under `Work`), and a `role` for the
  special ones, NULL for the member's own. The roles are the purposes in
  IANA's IMAP Mailbox Name Attributes registry, as JMAP names them, e.g.
  `inbox`, `sent`, `junk`, `trash`, or `snoozed`. Of Gmail's
  labels, `UNREAD` and `STARRED` are flags, not mailboxes.
  `made_by` says who made it: the `provider`, for Gmail's labels of type
  `system`, e.g. `INBOX` or `CATEGORY_SOCIAL`, or the `member`.
  `is_label` holds which are the labels a member sees.
- `messages`: one row per provider message, with amplop's own random `id`
  (a UUID, never derived from mail), Gmail's message and thread IDs, the
  provider's own timestamp (`internal_date`, Gmail's `internalDate`), the
  subject, the From, Reply-To, To, and Cc addresses as JSON lists of
  `name` and `address`, the provider's `preview` (Gmail's snippet), `seen`
  and `flagged`, and the `Message-ID`, `In-Reply-To`, and `References`
  headers a reply threads with. No body: content storage keeps that. An
  account has each Gmail message once, so a repeated step updates the
  row, which keeps its `id`.
- `message_mailboxes`: which mailboxes each message is in, perhaps none.
  An archived Gmail message is in no inbox but keeps its other labels.
  Each row names both sides with the account, through foreign keys on
  (account, ID), so PostgreSQL refuses a membership that joins two
  accounts' rows. Deleting a message or a mailbox deletes its rows.
- `sync_states`: one row per account, saved with it, with the full sync's
  `status` (`waiting`, `running`, `complete`, or `failed`), its
  `sync_generation`, the `position` the next poll asks for changes since,
  when amplop last confirmed the copy (`last_synced_at`), and when the
  member last asked to sync now (`sync_requested_at`), which only that
  request writes, for its limit and a poll's recheck. `failure` and
  `failed_at` say why and when the last sync, full or poll, failed, until
  one succeeds: `provider`, `token-unreadable`, or `internal`. A `failed`
  full sync always has one, and a `complete` account keeps a failed
  poll's. The position is text the provider's connector reads, e.g.
  Gmail's history ID in decimal, or, on an account the seeding tool made,
  the tool's own progress, so storage neither parses nor checks it.
  `mailboxes` and `messages` reference this row rather than the account's,
  so a disconnect deletes the account, then the sync state, then the mail,
  the order a sync write locks them in: the two never deadlock.

The migration lists, as comments, the columns IMAP and Outlook will need,
such as a folder's UID validity and a message's UID in each folder.

Every write goes through one method, `UpdateSyncedMail`, but the one
[`mailsync`'s README](internal/mail/mailsync/README.md) names: it writes a
`mailsync.Change` in one transaction: the mailboxes, the messages and
their mailboxes, the sweep of earlier generations, the conversations of
every thread these touched, the [content deletion](#content-deletion) of
what the deleted messages had stored, the
[search index](#search-index)'s job, and the new state. A
feature that must act on the same writes adds its job to that
transaction. Each message records the sync generation that last saved it
and the provider's version its state was read at, so a full sync deletes
what it did not see without comparing clocks, and a late write never
undoes a newer one; [`mailsync`'s README](internal/mail/mailsync/README.md)
says how, and `mailsync.Change` what one write holds.

`mailsync.Connector` is what synchronization reads from the provider, and
the `google` client implements it for Gmail. Every method only reads and
takes an access token from [Calling Gmail](#calling-gmail):

- `Mailboxes` lists the labels as mailboxes, `Position` returns the
  account's current history ID (`users.getProfile`), and `ListMessages`
  returns one page of message IDs, `listPageSize` of them
  (`internal/mail/provider/google/messages.go`), received after a time,
  in whole seconds, newest first, with or without Spam and Trash.
- `Messages` fetches metadata (`messages.get` in `metadata` format) for
  a page of IDs. Gmail's rules stay in `google`: `UNREAD` and `STARRED`
  become `seen` and `flagged`, the other labels mailboxes, and the
  snippet loses Gmail's HTML escaping. Headers are decoded with
  go-message: RFC 2047 encoded words in any charset it knows, quoted
  display names included, and address lists with groups. A list that
  does not parse is mended as enmime does (white space inside `<...>`, a
  missing comma), then parsed entry by entry, an entry that is no
  address kept as its text. Msg-ids are read leniently, past phrases and
  comments and across a fold, keeping their angle brackets. A message
  Gmail no longer has comes back as gone.
- `Changes` reads one page of `history.list` since a position and
  sorts each message it names into one list: deleted, whatever else
  happened to it; added, to fetch whole; relabelled, an update with the
  whole label set its last label record carries, `UNREAD` and `STARRED`
  as `seen` and `flagged`, at the record's ID as its version; or reread,
  when that record lists no labels, since Gmail leaves out an empty list
  too. Each label record's message
  lists its labels just after the record (observed on real Gmail).
  Gmail's 404 for a history ID it no
  longer keeps returns `mailsync.ErrPositionExpired`, which means a full
  sync; so does a position that is not a history ID, without asking
  Gmail.

What a sender writes is bounded by constants of
`internal/mail/provider/google`: each Gmail answer at `maxResponseBytes`
(`gmail.go`), but a message's content at `fullResponseBytes` in full
format and `attachmentResponseBytes` for an attachment (`content.go`),
and each header at `maxHeaderBytes` (`headers.go`), cut on a whole
character before it is parsed; a longer `References` is read only at its
start and its end, half of that each. Of what parses, each address list
keeps `maxAddresses` entries (`headers.go`), and `References` the first
msg-id and the last ones, `msgid.MaxReferences` in all. Invalid UTF-8
and NUL, which PostgreSQL's `text` and `jsonb` refuse, become U+FFFD in
every stored string. A message whose headers pass `maxResponseBytes` is
fetched again without them. None of these can make a message fail to
save, which would stop the account's sync.

Gmail limits the quota units a user may spend in a minute, and each kind
of fetch costs its own number of them. An account's `Messages`,
`Message`, and `PartContent` calls share one pace, `fetchUnitsPerMinute`
of those units, whose comment says what it leaves room for and which
process's fetches it counts; `fetchConcurrency` bounds one call's
fetches in flight (both in `internal/mail/provider/google/messages.go`).
A call whose wait for the pace would outlast its context's deadline
returns `provider.ErrBusy` at once, sending nothing. How a
`mailsync.Connector` call retries, when it returns `provider.ErrBusy`
for the job to try later, and what its errors hold is in [What holds for
every
connector](internal/mail/provider/README.md#what-holds-for-every-connector).
The Google client's own logging is off, since at
`GOOGLE_SDK_GO_LOGGING_LEVEL=debug` it would log whole answers.

## Logs and request IDs

`amplop start` and `amplop migrate` write text logs to stderr, and log
amplop's version first, before anything can fail. `amplop start` then writes
one line per request with its method, path, status, and duration. A request
that was only told the copy's state has none: a health check answered 200 or
`stopping`, or any `GET` answered `updating`, which Docker, a proxy, and a
waiting page ask again and again. Nor has a message part's download cut off
midway. A request answered with a problem adds the problem's name, and the
member's ID when the operation needs a session and one was found. One
answered with a 5xx or a 499 also holds the error behind it, as `err`. One a
limit refused (429) also says how long to wait and which client it was. A
500, which amplop has no answer of its own for, logs at `ERROR`; any other
5xx, and a 429, logs at `WARN` unless its problem is marked with
`httpapi.Routine`, as the 503 of a write to a copy that is not ready is. A
handler panic returns a 500 Problem Details response, whose line has
`err="request panicked"`, and logs `msg=panic` before it with the panic
value and its stack trace; the value never reaches the client. A
handler's answer that cannot be written, or a panic once the answer has
begun, can leave `msg=panic` too: the request's line then keeps the status of
the answer that had begun, and its `err` if it has one.

A line's level says how soon someone who runs amplop should look at it:

- `INFO`: it went as meant, or what stopped it is a member's, a visitor's,
  or a client's matter, e.g. any 4xx but a limit's, an email skipped since
  its account is gone or over its limits, an account its member must
  reconnect, a limit clients meet in ordinary use, or a write to a copy
  that is not ready yet.
- `WARN`: something failed and amplop has an answer for it: it tries again,
  leaves a part out, or answers with a 502 or a 503. Or a limit refused
  something, someone seems to be guessing a member's password, or the
  setup needs a look. E.g. a mail server that does not answer, unread
  counts left out of an answer, any other limit's refusal, or a setup
  token left in the configuration. A background job that failed, or that
  could not send its email, is a warning whatever its cause.
- `ERROR`: something failed and amplop has no answer for it, e.g. a 500, a
  panic, search settings Meilisearch refuses, or a start or a command that
  failed.

The workflow library chooses the levels of its own lines: at `ERROR` it
also logs `context canceled` when a copy stops, which needs no action,
and a step it will try again. The lines of net/http's server are all at
`ERROR`. Of what a library writes to Go's standard logger, only the file
and line it came from is logged, once for each, at `WARN`.

A line names things by what amplop gave them: a member by ID, and their
things by theirs, e.g. a connected account or a message; an operation by
its method and path; a problem or an outcome by its name. A client is
named, by the address or prefix the limits count, only where a limit
refused or skipped something. No line holds what a member or a visitor
typed, e.g. an email address or a search, nor what a message holds, e.g.
its subject or its sender, nor a secret. So the request line leaves out
the query string, and no operation of amplop's takes any of these in its
path; a path, or a value in one, that amplop does not know is logged as
sent. The exception is a setting, which a line may hold without its
secret, e.g. the mail server's user name, often an email address, when a
send fails, or the database's address at each start. So is the IP
address and port in a line `outbound connection refused`, which a
member's client may have typed: it shows an operator which machine
someone tried to reach. An error is logged as it is, so code that hands
such text to a library or another server keeps it out of the error: of a
provider's answer only the status and reason codes stay, and of a mail
server's reply only its start, without the credentials and the
recipient's address, and nothing when the message carries a secret; of a
client's broken connection only the cause stays, and of a request's body
that could not be read, nothing that was sent.

Each response has an `X-Request-ID` header, and that request's log lines
carry the same value as `request_id`, including warnings services log while
serving it, e.g. a failed email send. Quote it when reporting a failed
request. An incoming `X-Request-ID` that parses as a UUID, e.g. nginx's
`$request_id`, is reused unchanged; any other value is replaced.

`cmd/amplop` builds one root logger with `logging.New`, and `server`
passes it to `httpapi` and to each area's `New`, which hands it to every
service that logs. A line gets `request_id` when it is logged with the
request's context, e.g. `logger.WarnContext(ctx, ...)`; in middleware,
the `*gin.Context` itself serves. The request's line holds the cause of a
failure that became the answer; code that goes on without a part, e.g.
without the unread counts, logs that failure itself. The exception is
`email-not-sent`: its request's line holds only the step that failed, and
the line `system email send failed` holds the rest.

## Checks

[`.golangci.yml`](.golangci.yml) sets the Go linters, one of which reads
amplop's own rules in `internal/gorules`, and
[`.go-arch-lint.yml`](.go-arch-lint.yml) which package may import
which; `make lint` runs both, and the query files' check of
[Queries](#queries). `make fix-backend` applies the fixes
[testifylint](https://github.com/Antonboom/testifylint) offers and
deletes each `//nolint` nothing needs.

Database tests start their own throwaway PostgreSQL in Docker
([Testcontainers](https://golang.testcontainers.org)), Gmail tests one
[Google emulator](#google-emulator) container per test program, so Docker
must be running; without it they fail. They never touch the Compose
services. PostgreSQL and Meilisearch run in the images
`docker/compose.yaml` pins; `TestUpgrade` also starts an older
Meilisearch.
[Server tests](#server-tests) says what the server's tests start.
Go's test cache does not see files outside `backend`, such as
`docker/compose.yaml`, `docker/README.md`, whose table of limits and some
of whose SQL statements the tests read with
`internal/testkit/deployguide`, `google-emulator/`, or the queries of
`measure/`: after changing one, run `go test -count=1 ./...` so cached
results are not reused.
`make test-backend-race` runs the Go tests under Go's race detector;
`make check` does not.
[Checks on GitHub](../CONTRIBUTING.md#checks-on-github) says which runs
there do.

## Writing tests

Tests check results with testify's `require` and `assert`
([docs](https://pkg.go.dev/github.com/stretchr/testify)); nothing else
from testify is used. Both report a failure; they differ in what
happens next:

- `require` stops the test. Use it for any value a later line depends
  on, e.g. a decoded body read by the next check.
- `assert` lets the test go on. Use it for checks that stand alone, so
  one run reports every mismatch.

A JSON number decoded into `any` is a `float64`. Check it with
`assert.InDelta(t, 404, body["status"], 0)`, which is exact.

A fixture a test reads, e.g. a recorded Gmail answer in `testdata`, is
embedded in the test with `//go:embed`, not opened from disk. Go's test
cache keys a file a test opens by its modification time, which every
checkout changes, so a package that opens one never reuses a cached
result on GitHub; an embedded file is part of the test binary and keyed
by its content.

A package whose tests need PostgreSQL starts it in its `TestMain` with
`postgrestest.Main`, and each test takes a database of its own:
`postgrestest.Migrated` as `amplop migrate` leaves one, or, for a test of
a migration, `Empty` or `MigratedTo` a version. The kit sets no
`PGPASSWORD`, so code that drops the password cannot sign in: amplop's
database settings take the kit's URL apart, as `postgrestest.Address`
and `postgrestest.Password`. That password is random text no log line
holds unless it leaked. A test that checks that
one transaction waits for another holds the first open, e.g. paused in a
storage callback with `postgrestest.HoldInCallback`, and starts the
second with `postgrestest.Blocked`, which returns once a query waits for
a lock rather than matching the waiting query's text; the test's own
checks show what the overlap changed, e.g. that the second request saw
the first one's result. A test
that checks that an operation does not wait for a lock the test holds
runs it with `postgrestest.NotBlocked` instead. The test gives the
operation `t.Context()`. When the waiter is not the test's own, e.g. a
job of a worker the test started, `postgrestest.WaitForLockBy` names it
by its connections' `application_name`, e.g. `amplop worker worker` for a copy in the role `worker` under its default name. A test that waits for its own goroutines' results takes them
with `postgrestest.Receive`. The helpers' docs say when each fails, and
why.

A test of a wait in code that uses no network, e.g. a limit on checks
in flight, runs in Go's `testing/synctest`, whose `synctest.Wait`
returns once every other goroutine of the test is durably blocked.
A test of a wait on the database may too: `internal/infra/postgres/migrationlock_test.go` says why.
In any test, a time limit may only fail the test, never pass it.

A test that sends mail starts a mail server of its own with `smtptest`:
`smtptest.Server` records the messages it accepts and refuses a step on
request, and `smtptest.Scripted` answers from a script, for replies no
real server sends, e.g. a garbled one. A server behind TLS presents a
certificate from the test program's own authority, which
`tlstest.TrustCA`, called from `TestMain`, makes the program's only
trusted one, so a client built as amplop builds it trusts the server.
A test that needs Gmail starts its own [Google emulator](#google-emulator)
with `googleemulator.Start`.

A test reads in three blocks split by blank lines: setup, action, and
checks. An error check that guards the action sits right under it:

```go
cfg, err := Parse(validEnv().get)
require.NoError(t, err)

assert.Equal(t, "127.0.0.1:8080", cfg.HTTPAddr)
```

When a block is hard to see from its code, e.g. an action that takes
several steps, start each block with a sentence saying what it does:

```go
// Given a worker whose job waits for a row the test holds.
holder := takeLocks(t, deployment, ...)
worker := deployment.StartCopy(t, workerOptions)
postgrestest.WaitForLockBy(t, deployment.DB, ...)

// When the worker crashes, the row is let go, and a new worker starts
// under its name.
worker.Crash(t)
require.NoError(t, holder.Rollback(t.Context()))
deployment.StartCopy(t, workerOptions)

// Then the new worker ends the job and sends its mail.
deployment.WaitForJobs(t)
require.Len(t, mailServer.Messages(), 1)
```

### Where a test sits

A test sits at one of six places. Five sit at boundaries that rebuilding
the inside does not move, of four kinds: the HTTP contract, the stored
state, the edge to an outside system (places 3 and 4), and the browser;
the sixth is a rule. A test of an inner part is kept or written only
where a rule deserves a pure-function test of its own.

1. **The HTTP API on a real PostgreSQL** tests what a client sees: the
   answer, its status, and what was stored. These are the
   [server tests](#server-tests), e.g. `TestMembersJoinedAt` in
   `internal/server/apitests`.
2. **A storage function on a real PostgreSQL** tests locks and
   transactions that must not interleave, e.g.
   `TestOutgoingSendsCounted` in `internal/mail/mailstore`, where a
   send holds the member's lock while a second waits for it.
3. **A job step, with a failure forced at the edge to an outside
   system,** tests that mail is not lost or sent twice when a step dies,
   e.g. `TestWorkerCrashDuringSend` in `internal/server/apitests`.
4. **amplop's connector to an outside system, against a scripted
   stand-in for one exchange,** tests what amplop sends and how it reads
   each answer, e.g. `TestSendAnswers` in
   `internal/mail/provider/google`, whose cases follow Gmail's
   documented errors. The stand-in keeps no state, and each case says
   where its script comes from: a recorded answer, the protocol's text,
   or a documented error.
5. **The web app in a real browser, against a fake server,** tests what
   a member sees and does, e.g. "saves and sends a test, from the button
   or Enter in a field" in the web's
   `src/features/identity/system-email/page.browser.test.tsx`
   ([Checks and tests](../web/README.md#checks-and-tests)).
6. **A pure function** tests a rule, e.g. `TestParse` in
   `internal/util/emailaddress`, which holds what counts as an email
   address.

`TestAuthenticateUnknownEmailHashes` in `internal/identity/account` sits
outside them, because the check of an unknown email's password shows in no
answer, row or log line, only in the time the answer takes.
So do the tests of one pass of the sync schedule in
`internal/mail/mailsync`, e.g. `TestScheduleShared`: that runs share a
pass, when it gives up, and how many accounts it probes at once show in
no answer or row, so a stand-in for storage holds the pass halfway.

In the Go tests, a stand-in plays only what is outside the build under
test, e.g. Gmail (the [Google emulator](#google-emulator)), a mail server
(`smtptest`, above), the search engine, the clock
([Server tests](#server-tests)), a failure forced at the edge to an
outside system, as `Emulator.Hold` forces one at Gmail's, or an older
build of amplop that left a job run behind
(`dbosutiltest.LeaveOlderRun`). But for the tests of the sync schedule's
pass, it never plays this build's own database code or services: a test on
such a fake passes when the fake agrees, not when amplop does.

Each promise is tested once, at the boundary that holds it. Before adding
a test, find what already holds its promise: a test that combines parts
each already proven, e.g. every operation against every caller when one
test shows the check runs on every operation and another that the session
lookup works, catches nothing either one misses.

### Rebuilding a part under its tests

When the inside of a part is rebuilt, e.g. a feature's service or its
storage, its tests come first:

1. Write the part's tests at the six places above, green on the old
   code, and commit. A storage test calls the store's methods directly,
   never a service: a rebuilt constructor may take other arguments,
   which no rename can follow.
2. Rename or retype what the rebuild changes, e.g. a function or an
   argument's type, in the code and in every test, old and new, and
   nothing else, then commit. The compiler checks a rename, and no test's
   check changes its meaning.
3. Rebuild the inside, with the tests at the six places untouched, and
   commit. Green means the behaviour was kept. An old test outside the
   six places that no longer compiles, e.g. one that fakes an interface
   the rebuild merged away, may go in this commit once a new test holds
   its promise.
4. Delete the remaining old tests and the fakes.

No commit changes a part's inside and its tests at these places
together, except a rename or retype that changes nothing else, or green
would show nothing.

### Server tests

A server test checks what a client sees, over HTTP, from real copies of
amplop on a PostgreSQL database of the test's own. It lives
in `internal/server/apitests`, in a file named for what it tests: the
handler file whose operations it calls, e.g.
`connectedaccount_connect_test.go` for `connectedaccount_connect.go`,
a part of the server or the kit, e.g. `worker_test.go`, or another
command whose work a copy then serves, e.g. `seed_test.go` for
`cmd/amplop-seed`. A test whose subtests share one deployment across
several handler files sits in the feature's file, e.g.
`conversation_test.go` for the reads of `conversation_list.go`,
`conversation_places.go`, and `conversation_read.go`. Every test there
calls `t.Parallel()` itself, so the package's tests run side by side, and
the package's `TestMain` calls `servertest.Main`. A rule on the whole
exported contract needs no server and sits in
`internal/server/contract_test.go`.

A test sets up a deployment with `servertest.NewDeployment`: a database,
a clock, and Gmail on request, with no process running. It starts copies
of amplop on it with `deployment.StartCopy`, as `server.Run` builds them,
in any role, one copy or several, on a database of this release or of an
older one (`Options.Version`), and sends its requests with
`deployment.Client` or a client signed in as one of the "with users"
template's accounts, `deployment.Admin(t)` or `deployment.Member(t)`.
Every answer those clients get is checked against the API spec the
server exports, with [kin-openapi](https://github.com/getkin/kin-openapi).

The kit's doc comments say what each part does and when it fails the
test; `go doc -all ./internal/server/servertest` lists them. Start with
`NewClient` for the requests a client sends, `SpecCheck` for what the
check covers, `Spec` for the spec it checks against, `CopyOptions` and
`Deployment.LaunchCopy` for a copy's settings and roles, `Copy` for how
a copy ends, `Deployment.Clock` for the times that stay real, and
`Deployment.WaitForJobs` for jobs.

The template made its accounts a minute before the clock's start. It has
no saved system email settings (`servertest/users.go` says why): a test
that sends mail saves its own `smtptest` server's settings; without them,
amplop sends none. The per-client request limit refills by
the clock, so under a clock that never moves, a client that sends one
public write more than 20 times gets 429s.

## Migrations

The database schema changes through numbered SQL files, called
migrations, in `backend/internal/infra/postgres/migrations`. Each
file has an `Up` part that applies the change and a `Down` part that
undoes it. A column that holds a sealed secret ends in `ciphertext`.
`amplop start` applies the files the database has not seen
yet and records them, before it serves; `amplop migrate` does the same as a
step of its own. Both then create or
upgrade the workflow tables [DBOS](https://docs.dbos.dev) keeps
background work in, in the `dbos` schema. Their migrations ship inside the
DBOS Go SDK, not as files here, and have no Down part.
One PostgreSQL lock, the migration lock, covers both steps.
A copy or a `migrate` that finds it held and has something to update waits for it with no limit, and says in the log that it waits; one with nothing to update goes on.
One whose PostgreSQL stops answering during the wait stops with an error (`lockAnswerTimeout`, `internal/infra/postgres/heldlocks.go`).

A program refuses a database that is too new for it or that skipped a
release. One that uses the database as it is, e.g. `amplop recover-admin`,
also refuses one that lacks one of its migrations or a first finished
update, or one with a recorded restore it was not prepared after. It says
what to do (`internal/infra/postgres/program.go`).
Opening the database is the check, so a command has no step of its own to leave out: `postgres.Open` and `postgres.OpenDBOS` ask whether the program may use the database as it is, and `Migrate` asks before it waits whether a later release keeps the program out, and under the migration lock whether the program may update it.
A command that works before an update opens the database with `postgres.OpenBeforeUpdate`, which asks only whether the program may update it from the release it is at.
`amplop record-restore` does not ask even that: `ConnectAndRecordRestore`'s comment says why.
A recorded restore counts as something to update: `Migrate` then prepares the database for use, after the migrations (`internal/infra/postgres/restore.go`), with the steps each area hands it.
`server.Migrate` collects those (`identity.RestoreSteps`, `mail.RestoreSteps`) for `amplop start` and `amplop migrate`; a program that passes none, e.g. the seeding tool, is refused a restored database.
Neither the command nor the work goes on while a copy runs: every copy, in any role, holds one PostgreSQL lock, the copy lock, for as long as it runs, taken after its update and before it opens the database (`postgres.HoldCopyLock`), and `postgres.CheckCopiesStopped` asks whether anyone holds it.
A lint rule says where a connection may be opened
([`.golangci.yml`](.golangci.yml)); `HoldLock` and
`ConnectAndRecordRestore`, which do not check, say why. What a release
knows of the ones before it is in `release.go`, beside the check.

After a migration, the release before the new one can run on the new schema, [during an upgrade and after going back](../docker/README.md#upgrades).
Every migration must therefore keep the previous release working: add tables and columns, and remove old ones only in a later release.
After going back, the previous release also runs beside the search settings the new one sent, so those too only add what the new release needs, and remove nothing the previous one uses.
Background work a release left unfinished resumes in the next one, so it must keep working across releases too.

Upgrading the SDK can bring new workflow table migrations. Review them
like amplop's own: the release before must keep working on the migrated
tables. `dbos.MigrationStatements("dbos", n)` in Go lists the SQL from
version `n` on; `SELECT version FROM dbos.dbos_migrations` shows a
database's current version.

The role in `AMPLOP_DATABASE_URL` must be able to connect to its database, to create a schema in it, and to create tables in the schema it uses: `public`, unless the `search_path` names another.
With `public`, the role that owns the database can do all three, e.g. the one a Docker PostgreSQL makes from `POSTGRES_USER`, as in `docker/compose.dev.yaml`.
For any other role, here `app`, the owner runs this, connected to that database:

```sql
GRANT CONNECT, CREATE ON DATABASE amplop TO app;
GRANT CREATE ON SCHEMA public TO app;
```

A role that uses a schema it made itself, e.g. with `CREATE SCHEMA mail`, needs only the first line.

Your own PostgreSQL must be version 18, on Linux, macOS, or a BSD; an update refuses another major version.
Make the database with the encoding `UTF8` and PostgreSQL's built-in locale `C.UTF-8`, whose sort order no update of the operating system changes.
Both are fixed when the
database is made, and an update refuses another encoding, and a locale
whose order an update can change unless the setting below accepts it:

```sql
CREATE DATABASE amplop OWNER amplop TEMPLATE template0
    ENCODING 'UTF8' LOCALE_PROVIDER builtin BUILTIN_LOCALE 'C.UTF-8';
```

PostgreSQL lets every role of a server connect to a new database, and any role that is connected can take the migration lock, so on a server you share with other applications one of them could hold up an update.
Keep them out:

```sql
REVOKE CONNECT ON DATABASE amplop FROM PUBLIC;
```

The role that owns the database can still connect, and any other role amplop signs in as needs the `GRANT CONNECT` above.

If your host makes the database for you and the update refuses its locale,
`AMPLOP_DATABASE_ALLOW_UNSAFE_LOCALE=true` accepts it. A change of that
server's operating system, image, or ICU can then change how text sorts,
and an index built before it misses rows, so amplop may not find what it
saved, or save it twice. An update, and so a start, refuses the database once PostgreSQL
reports such a change. To repair it, stop amplop and run, as the role that
owns the database, which on a hosted one may be the host's:

```sql
REINDEX DATABASE amplop;
```

Only when that ends without an error, run the second, which tells
PostgreSQL that the indexes are right, so an update accepts the database
again:

```sql
ALTER DATABASE amplop REFRESH COLLATION VERSION;
```

When the first answers `could not create unique index`, something was
saved twice: remove one of the two rows that hold the value it names, then
run it again. When the second answers `invalid collation version change`,
PostgreSQL moved to another C library, e.g. from its Debian image to its
Alpine one: dump the database and restore it into a new one, or go back to
the image before and run `REINDEX DATABASE amplop;` again there, since the
first run sorted the indexes for the new image.

PostgreSQL keeps no version for the operating system's own `C.UTF-8`, nor
for any of its locales in the Alpine image, so an update cannot see a
change there: run `REINDEX DATABASE amplop;` after each one yourself.

The API also answers labels in that locale's order. No setting accepts
another encoding.

Go does not read `.env`, so load it into your shell first. From
`backend`:

```sh
set -a; . ../.env; set +a
go run ./cmd/amplop migrate
```

| Variable | Default | Meaning |
|---|---|---|
| `AMPLOP_DATABASE_URL` | none, required | Where PostgreSQL is and who signs in, without a password, e.g. `postgres://amplop@127.0.0.1:5432/amplop?sslmode=disable`; see Configuration above. |
| `AMPLOP_DATABASE_PASSWORD` | empty, pgx's own sources | That role's password; see Configuration above. |
| `AMPLOP_DATABASE_ALLOW_UNSAFE_LOCALE` | empty, refuse one | `true` accepts a database whose locale an update can change, as above. Any other value stops `migrate`. |

For development, the `Makefile` runs the
[Goose](https://pressly.github.io/goose/) command at the version `go.mod`
pins, with the `GOOSE_*` settings in `.env` and the password from
`AMPLOP_DATABASE_PASSWORD`. From the repository root:

```sh
make db-status                # applied and pending files
make db-rollback              # undo the last applied file
make db-reset                 # empty the database, then migrate again
make db-migration NAME=add_x  # next numbered file
```

A running `make dev` applies the new file at its next rebuild, so stop it until the file is finished.

Until the first release, amplop is deployed nowhere, so a schema change
edits the migration that made the table rather than adding one that
alters it; amplop keeps no compatibility with unreleased schemas.
A database that already applied it, e.g. your `.env`
stack, then needs `make db-reset`, losing its data, and its accounts
connected again. After the first release, never edit a migration a
deployed database has applied; add a new one.

## Queries

Queries are SQL files in the `queries` folder of each area's database
package, `backend/internal/identity/identitystore/queries` and
`backend/internal/mail/mailstore/queries`, and of the database kit,
`backend/internal/infra/postgres/queries`. [SQLC](https://sqlc.dev) reads
them together with the migrations and generates typed Go methods, e.g.
`LockUser`, into the `sqlc` package beside each folder; there,
`models.go` lists the tables a query returns whole. An area's features
share one package, so a query's name repeats its table's name, e.g.
`InsertSignInChallenge` for `transient.sign_in_challenges`. SQL writes a
table or view of the schema `transient` with that schema, as here, and
every other one without; the comment above `CREATE SCHEMA transient`, in
`00001_create_transient_schema.sql`, says which tables sit there. The
generated model of one starts with `Transient`, e.g.
`sqlc.TransientSession`. A query file is named for the feature that owns
its tables, and only that file writes them. Another feature reaches an
owner's write through the owner's query, or a function in the owner's
store file, inside a transaction, and through the owner's service outside
one. The seeding tool, `internal/seed`, calls the stores directly: it
writes mail nobody sent, which no service allows.
The database kit empties the schema `transient` after a recorded restore, with SQL built from the catalog (`emptyTransient`), which the check below does not see.
Which query file may write or name which table is checked by `make lint`, with the program in
`internal/infra/postgres/querylint`, whose `rules.go` lists each table's
owner. The same program refuses SQL that changes or ignores case without
a collation. A query names every column it reads or returns, never `*`,
even when it takes them all: a later migration that adds a column then
changes no query by surprise, and a reader sees what each query reads.
SQLC still maps a list of every column to the table's model, e.g.
`sqlc.OutgoingMessage`. Settings are in `backend/sqlc.yaml`. After
changing a query or a migration, regenerate from the repository root and
commit the result; never edit it by hand:

```sh
make generate-sqlc
```

SQLC, and the query files' check, parse SQL with PostgreSQL's own C code,
so they need a C compiler, e.g. gcc. SQLC's first run builds it, which
takes about a minute.

## Package layout

The Go code in `backend/internal` has one package per feature for its
rules, in two areas: `identity/` (accounts, members, first-administrator
setup, administrator recovery, sign-in, two-factor, registration, email
verification, password reset, system email, maintenance, the notice after a
restore) and `mail/` (connected mailboxes and what is in them). One package
per technology connects those rules to the outside world, and each sits in
the area it serves.
The HTTP handlers sit in each area, `identity/identityapi` and
`mail/mailapi`, on the HTTP kit `infra/httpapi`; so does the database
code, `identity/identitystore` and `mail/mailstore`, on the database kit
`infra/postgres`, and so do the background jobs,
`identity/identityjobs` and `mail/mailjobs`, on the job kit
`infra/dbosutil`. Each area's own package, at the area's root, builds
every feature of the area, for `server` to mount.
[`.go-arch-lint.yml`](.go-arch-lint.yml) holds the import rules.

- `systememail`, like every feature package, holds the feature's types, its
  rules, its `Service`, and a `Storage` interface listing what it needs
  saved. It reaches a server or a database only through interfaces it
  declares, so its tests need neither.
- `identityapi` and `mailapi` register their area's operations, each on
  the group of its access level, e.g. `api.Member()`. Handlers hold a
  feature as its `*Service`, e.g. `systememail` or `conversation`.
- `httpapi`, the HTTP kit, knows no feature. Identity's session check
  reaches it as a value of the kit's `Checker` interface.
- `identitystore` implements each identity feature's `Storage` on its
  `DB`, and `mailstore` each mail feature's. A write that must save
  several features' data together is one `DB` method running one
  transaction, as `CompleteSignIn` does for a session and the two-factor
  code it consumes. Method names must be unique within an area's `DB`;
  when two clash, qualify the newer one.
- `smtp` is a technology package: it implements the `Sender` interface
  that `systememail` declares, using the emersion SMTP libraries. A
  technology package is named for its technology. `meilisearch`
  implements `search`'s `Index` the same way. A technology package that
  serves a single feature sits under it:
  `systememail/smtp`, `search/meilisearch`, `messagecontent/folder`.
- `folder` keeps the [message content](#message-content-folder): it
  implements the `Store` interface that `messagecontent` declares on a
  folder of the server's disk, with Go's standard library alone.
- A helper that knows no feature, and that both areas or code outside
  them use, sits in `util/`, a package each, named for its rule:
  `emailaddress` (the address rule), `attemptlimit` (the window count),
  `randomsecret` (emailed link secrets and their hashes), `clientprefix`
  (which addresses count as one client), `encryption` (stored secrets
  under a rotating key list), `sensitive` (a secret that prints as a
  placeholder and that encoders refuse), `access` (the levels an
  operation asks of its caller), `memberid` (a member's ID), `duration`
  (durations in words), or `microtime` (the clock, at the precision
  PostgreSQL stores).
- A helper that one area alone uses sits in that area's `util/`, a
  package each, named for its rule: `mail/util/msgid` (which msg-ids
  amplop writes, and how References is trimmed, for sync and replies)
  and `identity/util/passwordhash` (Argon2id hashes of passwords and
  backup codes).
- `infra/` holds the machinery that knows no feature: `config`,
  `dbosutil`, the job kit (a worker that opens DBOS, saves queues,
  schedules and cleanups, launches and shuts down, and a client that
  saves runs in a caller's transaction), `logging` (how loggers are
  built and tagged with the request, and what stays of Go's standard
  logger), `outbound` (the guard on connections to addresses someone
  chose), `postgres`, the database kit (the connection pool, the check
  that this release may run on the database, the migrations, the record of
  a restore and what the update does after it, audit events,
  `attemptstore`, which saves the attempts that limits count, a session's
  advisory lock, and `querylint`, the query files' check), `httpapi`, the
  HTTP kit, and `webapp`.
- `gorules` holds amplop's own lint rules. Only the linter builds it
  (build tag `ruleguard`), so it is in no binary and in no component of
  `.go-arch-lint.yml`.
- A feature uses another feature through its `*Service`, which the area's
  `New` hands it: `emailverification`, `registration`, `passwordreset`,
  `recovery`, and `restorenotice` send through the `*systememail.Service`. The
  one exception is `session`, which checks codes through `totp`'s `*Verifier`
  ([why](internal/identity/totp/README.md#why-the-code-check-is-a-type-of-its-own)).
  A feature may import another's plain rules directly: `registration` uses
  `account.ValidatePassword` and `account.User`.
- `account` holds what the identity features share about one account:
  `User`, `Role`, the stored credentials and their check, and the
  password rule. `members`, `setup`, and `recovery` are features of their
  own that import it.
- `google`, like `smtp`, is a technology package: it implements the
  Google side `connectedaccount` declares for its connect flow, its token
  access, and its revocations: the OAuth client, the ID token checks, the
  refresh token trade, revocation, and Gmail's `users.getProfile`;
  `outgoingmessage`'s `Connector`: `messages.send` and the check after an
  unanswered send; `mailsync`'s `Connector`, the Gmail reads
  synchronization makes; `conversation`'s `Connector`, the thread calls a
  member's actions make and where Gmail's web app shows a conversation;
  and `label`'s `Connector`, the label writes. It uses `golang.org/x/oauth2`
  and Google's Gmail client, whose types stay inside it; Gmail calls take
  `connectedaccount`'s `AccessToken`. It also implements
  `messagecontent`'s `Connector`, a message's content in full format and
  one part's bytes, turning a Gmail message's parts into
  `messagecontent.Received`, the provider-neutral input of its `Parse`.
  It serves six mail features, so it
  sits in `mail/provider/`, where a second mail provider's package would
  sit. `mail/provider` itself is a package, which holds what the mail
  features share about a mail provider and imports no feature.
- `googleemulator` starts the [Google emulator](#google-emulator) for
  tests, each with its own seed, and holds a reply on a test's word.
- `smtptest` runs mail servers for tests that send system email, and
  `tlstest` gives a test program the certificate authority those
  servers' certificates chain to.
- `postgrestest` gives each test its own PostgreSQL database, copied
  from a template, waits for a query blocked on a lock, and holds a lock
  open in a storage callback. It sits under the database kit,
  `infra/postgres`, whose migrations it applies.
- `dbosutiltest` leaves a job run in a test's database as an older build
  of amplop saved it, for a test that this build resumes it. It sits
  under the job kit, `infra/dbosutil`, and imports nothing of it, so the
  kit's own tests can use it too.
- `messagecontenttest` holds the contract of `messagecontent`'s `Store`,
  which the tests of each package that implements it run. It sits under
  the feature that declares the interface.
- `servertest` starts amplop for a test: copies in any role, and
  clients whose answers it checks against the API spec
  ([Server tests](#server-tests)). It sits under `server`, named for the
  package it tests with `test` added. `server/apitests` holds the tests
  that use it.
- `deployimage` reads from `docker/compose.yaml` the images tests start,
  the options PostgreSQL makes its databases with, whether it runs under
  Docker's init process, and the environment it gives a service.
- `deployguide` reads the table of limits in `docker/README.md`, whose
  numbers each limit's test holds to its constants, and the guide's SQL
  statements that list or end database sessions, which tests in `postgres`
  and `server` run.
- `deployguide`, `deployimage`, and `tlstest` serve several packages' tests
  and know no feature, so they sit in `internal/testkit/`.
- A test kit that plays the other side of one package sits under it:
  `systememail/smtp/smtptest` plays the mail server `smtp` talks to, and
  `provider/google/googleemulator` Google.
- `webapp` embeds the built web app and serves it as a static site:
  files, the shell for browser routes, caching, and the CSP. It knows the
  build's layout, not the web app's code. `httpapi` takes its `Build` and
  sends it the reads outside `/api`, keeping the API's 404 and 405 for
  the rest; its tests load a build of two files from an
  `fstest.MapFS`.
- `identityjobs` and `mailjobs` are each area's technology package for
  [Background work](#background-work): `Register` registers the area's
  workflows, queues and cleanups on the job kit's worker. Their steps
  call features' plain methods. `Register` takes the `*Service` of each
  feature its jobs call as an argument, e.g. `*recovery.Service`, and a
  connector as an interface it declares, e.g. mail's content store.
  Each `Client` saves workflows inside a storage transaction, from
  `recover-admin`, a request, or a worker's own steps:
  `identityjobs.Client` implements `identitystore.Jobs`, and
  `mailjobs.Client` `mailstore.Jobs`. They meet on pgx's `pgx.Tx`, which
  DBOS's API takes. A jobs package never imports its area's store: the
  store declares the interface, and the area's own package hands it the
  client.
- `identitycli` runs identity's command-line flows, `recover-admin`'s
  prompts, confirmation and summary, on a `Console` of standard types.
- `identity` and `mail` (`internal/identity`, `internal/mail`), each
  area's own package, build the area: `New` builds every feature's
  `Service` once, whatever the role, and keeps them unexported, in the
  two functions that call the area's two `Register`s with each service
  they use as an argument. It takes the database pool, the job client, the
  connectors and the few settings the area reads. Each area's README says
  how it is built and why: [`identity`'s](internal/identity/README.md),
  [`mail`'s](internal/mail/README.md).
  `MountAPI` mounts the area's operations on the API, through the
  area's `Register`, and `MountJobs` its jobs on the worker.
  `mail.New` builds every feature whatever the settings: without a
  Google client, one that needs Gmail refuses what needs it.
  `identity.RecoverAdmin` builds administrator recovery alone, from the
  pool and the job client, and runs `recover-admin` in `identitycli`, and
  `identity.StartMaintenance` and `identity.EndMaintenance` maintenance
  alone, for `start-maintenance` and `end-maintenance`.
- `server` runs a copy of amplop in a role. `Run` takes its settings,
  clock, logger, and listener as values, answers that the copy is not
  ready, updates the database, takes the copy lock, opens the database,
  the job client, and the content folder, builds the connectors, builds
  both areas once, and mounts the role's parts. What differs by role
  stays here: a copy that runs jobs takes its name's lock before the
  update, applies the search index's settings, then mounts the jobs and
  runs the worker with the kit settings, waits, and retries it is given,
  `DefaultJobs` in production (`jobs.go`). A copy that answers the API
  mounts the operations, loads `webapp`'s build for `ServeWebApp`, and
  serves the API; one in the role `worker` serves
  `httpapi`'s two health checks alone. `Contract` builds both areas with
  no database and connectors that never connect, for `amplop
  export-openapi` and the server tests' spec. `RecoverAdmin` opens the
  database and the job client for `recover-admin` and runs identity's
  recovery on the console it is handed, for the command and the server
  tests alike. `StartMaintenance` and `EndMaintenance` open the same two for
  `start-maintenance` and `end-maintenance` and say what they did.
  `ClearLimits` empties the table of attempts for `clear-limits` and
  records that in the audit log. `Migrate` updates the database with both
  areas' steps after a restore, for `amplop migrate` and a copy's start,
  and `RecordRestore` records a restore for `record-restore`.
- `config` reads the settings from environment variables, or from any
  lookup a test passes to `config.Parse`. It fills the settings no
  variable sets with amplop's values, e.g. the search index's prefix. It
  holds each secret, e.g. the database password or the setup token, as
  `sensitive.Text`.
- `cmd/amplop` is the command line: it reads the settings, takes the
  port, and calls `server` for `amplop start`, for `migrate`, for
  `record-restore`, for `start-maintenance`, for `end-maintenance`, for
  `clear-limits`, and for `recover-admin`, where it keeps only the
  terminal's echo; the other commands live there.
- `internal/seed` makes the made-up members and mail to measure on, and
  writes them through both areas' stores. `cmd/amplop-seed` is its command
  line. Neither ships.

### Files and sections

A package splits into files by concept, named for its noun, as `smtp`
does with `compose.go`, `signin.go`, and `redaction.go`. Give a part its
own file when it stands alone and is worth testing on its own, such as
`folder`'s `contentpath.go` (building and parsing files' paths) beside
`content.go` (reading, writing, and deleting the files).

### HTTP feature files

A feature's handlers sit in `<feature>.go`, which holds what its
operations share, e.g. shared paths, handler dependencies, and the
`register<Feature>` entry point. When one file needs headings to be found
in, each part of the feature, a few related operations, gets a file of its
own, `<feature>_<part>.go`. The entry point calls a `register<Operation>`
function for each operation, which registers it on the group of its access
level, e.g. `api.Member()`; the group gives it its access check and,
beyond `Public()`, its `Security`.

Inside a file, each operation's declarations stand together, in the
order the operations are registered: its types, `register<Operation>`,
`handle<Operation>`, `<operation>Responses`, and `<operation>Problem`.
Helpers used by only one operation stay with it. Handler types and
methods are private; operations without dependencies can use plain functions.

## Adding a feature

To add a feature, e.g. `account`:

1. `internal/<area>/<feature>`, e.g. `internal/identity/account`:
   types, rules, `Service`, and `Storage`. A rule worth a test of its
   own is a pure function, tested alone
   ([Where a test sits](#where-a-test-sits)).
2. A migration in `internal/infra/postgres/migrations` and
   `queries/account.sql` in the area's database package, e.g.
   `internal/identity/identitystore`; regenerate SQLC.
3. `internal/identity/identitystore/account.go`: the `Storage` methods.
   A lock or transaction that must not interleave gets a test of its own
   against PostgreSQL; the rest is tested through the operations (step
   5).
4. `internal/identity/identityapi/account.go`: follow
   [HTTP feature files](#http-feature-files). The handlers hold the
   feature's `*account.Service`, which a `registerAccount` entry point
   takes. Add an argument of that type to the package's `Register`, in
   the place the root `AGENTS.md` gives it, and call `registerAccount`
   there, which also adds a new tag with `api.AddTag`.
5. `internal/identity/identity.go`: build the service in `New` and pass
   it where `New` calls `identityapi.Register`.
   Test the operations through real requests on PostgreSQL, in a
   [server test](#server-tests) in `internal/server/apitests/account_test.go`.
6. Regenerate `api/generated/openapi.json`.

Each step can be its own commit.

A feature that connects to an address someone chooses in the app, or that
a message names, takes the dial function or the HTTP client of
[`infra/outbound`](internal/infra/outbound/outbound.go) that fits who
chooses it, built in `server`, as a constructor argument with no fallback:
the dial function as a function type, the client as an interface of the
connector's own with `Do`, since only `server` imports the package. A
connector that acts on a refusal joins the package's importers in
[`.go-arch-lint.yml`](.go-arch-lint.yml), for `ErrRefused` alone.
Its test checks, with `errors.Is` and `outbound.ErrRefused`, that
`169.254.169.254` is refused, and under the public rule `127.0.0.1` too: a
connection that only fails proves nothing.

### Adding a limit

A limit refuses or skips a request because there were too many like it.
amplop has one only where it protects one of three things: a secret from
being guessed; someone or something outside amplop, e.g. a stranger's
inbox, the operator's mail account, or a member's account at their mail
provider; or the server from one cheap script. That a member might do a lot
of something is no reason when it affects only that member and their
provider already limits it. An idea for a limit goes in an issue with the
event that would justify it, and is built after that event. A limit whose
reason is gone is removed.

Two counts are no limit in this sense: the cap on a member's sessions,
which refuses nobody, though the guide's table has it, and the wrong codes
that end one unfinished sign-in ([`identity`'s
README](internal/identity/README.md#decisions-across-features)).

Every limit has:

1. A comment on its constant that says what it protects and where its
   number comes from.
2. In the same comment, who can use it up for someone else, and why that is
   acceptable.
3. Its count where it holds:
   - Attempts over a period go in `transient.attempts` through
     `attemptstore`, and `attemptlimit` decides. The count then holds across
     copies of the server, `amplop clear-limits` clears it, and the cleanup
     deletes it.
   - Rows the feature saves anyway are counted where they are, when they
     stop counting within minutes, e.g. unfinished Gmail connections.
     `clear-limits` leaves these.
   - A count stays in memory only when it guards one copy's own work, e.g.
     running searches. It then clears itself within seconds.

   A limit `clear-limits` leaves is named in the last lines it prints.
4. A refusal with status 429, a problem type of its own, and `Retry-After`,
   which `httpapi.RetryAfter` adds. The request's log line then names it
   with no more code. One that clients meet in ordinary use, e.g. running
   searches, is marked `httpapi.Routine`.
5. If it skips silently instead, because a refusal would tell a stranger
   something: a log line of its own, and a sentence everyone sees on the
   page that asked.
6. A row in the table in `docker/README.md`, "Limits", and a
   `TestDeployGuide` beside the constant that holds the row's numbers to
   it. When it counts in `transient.attempts`, the row starts with the
   words that `clearedLimits` in `server` prints for it.

## Adding a background job

Background work runs in the worker, on DBOS; read
[Background work](#background-work) first. A job is a **workflow** made of
**steps**: DBOS records each finished step's result and, after a stop,
resumes at the first step without one. The rules every job follows:

- A step may run twice: when the worker stops during it, it runs again.
  Make each step safe to repeat, e.g. a delete, or an insert that ignores
  a row it already added. Where it cannot be, e.g. an email, decide
  whether a repeat is acceptable, as the recovery notice accepts a second
  copy, and record why in a comment on the step.
- A step that makes its own tries calls `dbosutil.Retry` inside one step
  and sets no retries of DBOS's: the loop waits as the job's `Retries`
  says and logs each failed try in the job's own words with the IDs its
  logger carries, where DBOS's own retry line names no request. A new
  job's retried step does so, also one that sorts its own errors, as
  `passwordreset.Service.SendNotice` does: `Retry`'s doc comment says how
  a try ends the tries. Identity's jobs call `Retry`; the sync's steps
  that `syncStep` runs still have a loop of their own, and mail's other
  retried steps still set DBOS's retries with `Retries.Options`
  ([#175](https://github.com/akhdanfadh/amplop/issues/175)).
- Steps call plain feature methods. The area's jobs package is handed the
  feature's `*Service`, or a small interface it declares for what it
  calls, as an argument of its `Register`, which the area's own package
  passes in `New`. Its `Register` registers the area's workflows and
  schedules, as `mailapi.Register` registers the area's operations.
- Bulk work runs in bounded batches, one step each, so a run makes durable
  progress and no statement runs long.
- Names DBOS records outlive the code: give the workflow a fixed name with
  `dbos.WithWorkflowName`, and, from the first release on
  ([Scaling](#scaling)), keep step names and add steps at the end. A run
  an older release started resumes on the new code, and DBOS fails a step
  whose name differs from the one it recorded at that position.
- A workflow name DBOS has recorded stays registered when its job is
  retired, as `dbosutil.Worker.AddCleanup`'s comment explains. A retired
  schedule is, once released, removed by name with `Worker.RemoveSchedule`
  at every start, never as "every schedule this worker does not know":
  during an upgrade an older worker would delete a newer one's.
- Inputs and outputs are saved as JSON in the database and kept with the
  run. Give a workflow IDs, and facts that are not personal data and
  will not change, e.g. when the recovery happened; let its steps read
  the rest. A step's output holds what later steps need to resume, e.g.
  the recovery notice's list of administrator IDs, and never a secret or
  personal data a later step can read itself. A step that must keep
  between its tries something that may not be saved, e.g. a link's
  secret, runs those tries around a function a feature method returns, as
  `runPasswordResetLink` does with `passwordreset.Service.LinkTry`. What
  the function keeps lives only in the worker's memory, so its first call
  must be able to start over after a worker stops, and a later call must
  check that what it kept still holds, as `LinkTry` does.
- A restored backup brings back runs that were pending. Say in the job's
  row of `mountedJobs` (`internal/server/jobs_test.go`) what a restore does
  to them: they go on, they are cancelled, or, for a run with a
  deduplication ID, they are cancelled and a schedule saves them again. One
  that must not go on, as it would send what is out of date, is cancelled
  in the area's `RestoreSteps`.

To add work to the [scheduled cleanup](#scheduled-cleanup), e.g. expired
rows of a new table, as password reset's links were added:

1. The feature: a method on the feature's `Service` that deletes one
   batch and returns how many and whether more may remain, as
   `emailverification.Service.DeleteExpiredLinks` does.
2. The area's database package: a query deleting up to a batch of
   expired rows with `FOR UPDATE SKIP LOCKED`, and its `DB` method,
   tested against PostgreSQL with a row another transaction holds, which
   it skips without waiting, as `DeleteExpiredEmailVerificationLinks` is.
3. The area's jobs package: an argument of `Register` for the feature's
   `*Service`, and one `AddCleanup` call in the feature's file, called
   from `Register`, as `identityjobs/emailverification.go` has, with a
   name that stays fixed and an interval, hourly or daily, with the reason
   for it.
4. The area's own package, e.g. `internal/identity/identity.go`: pass
   the feature's service where `New` calls the jobs package's `Register`.
   Test its run in a [server test](#server-tests) that fires the
   schedule, as `TestAttemptCleanup` does.

For a new scheduled job, follow the sync schedule in
`internal/mail/mailjobs/mailsync.go`: register the workflow under a fixed
name, called from `Register`, define its `ScheduleSpec` beside its name
and cron, and pass it to `Worker.AddSchedule`, which pauses it in server
tests so it fires only when a test fires it by name. Where its job cannot
run, `Register` removes the schedule with `Worker.RemoveSchedule`, as it
does the sync's while `connectedaccount.Service.Offers` says Gmail is not
offered. DBOS may start several of its runs at once, as the comment on
`Worker.AddSchedule` says, so a run must do no harm beside another of its
kind.

For a job that runs once per request, follow the recovery notice
(`internal/identity/recovery/notice.go`,
`internal/identity/identityjobs/recovery_notice.go`), whose
`emailAdministrators` (`administrators.go` there) sends any notice to every
administrator:

1. The feature: a type whose methods are the steps, e.g. one that lists
   the IDs a later step works through. The jobs package turns what a
   step returns into a value DBOS can save as JSON, e.g. member IDs into
   plain numbers.
2. The area's jobs package: an input struct holding IDs and no personal
   data, the workflow registered under a fixed name, with each retried
   step's tries made by `dbosutil.Retry`, then `Worker.Listen` with the
   queue its runs use, and an argument of `Register` for the feature's
   type. A job that sends amplop's email runs on `amplop.email`
   (`identityjobs.go`), one that calls Google in the background on
   `amplop.google`, and one a member waits for on Gmail, a send, on
   `amplop.google-send` (`mailjobs.go`), so it never waits behind long
   background runs; another kind of job adds its own queue there.
3. The area's own package, e.g. `internal/identity/identity.go`: pass
   it where `New` calls the jobs package's `Register`.
4. Save the workflow with the change that needs it, in one transaction.
   The feature's `Storage` method documents that it saves the job; its
   implementation in the area's database package calls a method of that
   package's `Jobs` interface with the transaction, which the jobs
   package's `Client` implements with `dbos.Enqueue` and the options
   `dbosutil.InTx` returns, as `UpdateRecovery` and
   `EnqueueRecoveryNotice` do. Identity's jobs enqueue with
   `portableInTx`, whose comment says what it adds and why. `InTx` makes
   cancelling the caller stop the enqueue; DBOS alone would not. The
   feature never sees the transaction or DBOS. A test makes the change
   fail at commit and checks that no workflow was saved.

   A feature's job adds its method to the area's `Jobs`, as
   `EnqueueRecoveryNotice` is in `identitystore.Jobs`. Its store tests
   save through the real job client and read what was saved from
   `dbos.workflow_status`, as the recovery store tests do
   (`recoveryStorage` and `savedNotices` in
   `identitystore/recovery_test.go`).
5. The area's own package builds its storage with the client, which the
   store's `New` requires: both roles get it from the area's `New`, for
   jobs requests and steps save, and `recover-admin` from
   `identity.RecoverAdmin`.

### Calling Gmail

A job that calls Gmail, e.g. synchronization or sending, takes an access
token for the account from `connectedaccount.Service.Token` in each step
that calls Gmail, and passes it to the `google` client's Gmail methods.
A token lasts as long as Google's `expires_in` said, usually an hour.
`Token` does what Google's refresh tokens need:

- It keeps each account's access token in the worker's memory, never
  stored, and hands it out again while its refresh token is still the
  saved one and more than `tokenRenewBefore` of it remains
  (`internal/mail/connectedaccount/access.go`). Every call still reads
  the account first, so every stop error comes as before, and drops the
  token of an account found stopped; keeping a new token drops the
  expired ones. When any Gmail call answers 401, the `google` client's
  transport calls the token's `Refused`, which drops it from
  `connectedaccount.Service` unless a newer one replaced it. What a call
  that met the 401 does next is in [Mail
  providers](internal/mail/provider/README.md).

- It saves a replacement refresh token Google sends before handing out
  the access token, and never revokes the one replaced.
- When Google refuses the refresh token (`invalid_grant`), it marks the
  account as needing a reconnect and returns
  `connectedaccount.ErrNeedsReconnect`; it returns that again, without
  asking Google, until the member reconnects. A job stops work for the
  account on it, as on `ErrNotFound` for a disconnected account and
  `ErrDeactivated` for a deactivated member's.
- When Google's token endpoint fails instead, e.g. in an outage, its
  error wraps `connectedaccount.ErrRefreshFailed`, so a job can tell
  Google's failure from its own storage's.
- It writes only against the token it read, so a reconnect or another
  job's replacement in between wins; it then reads again once, and
  returns `ErrCredentialChanged` if the token changed again. Saving a
  replacement clears a refusal another job recorded against the same
  token, since Google accepted that token to send the replacement.
- It reads the account, and reads it again just before returning, so
  an account disconnected, deactivated, or refused while Google answered
  gets no token. Its checks hold at that last read; a job
  that must not act for an account gone since, e.g. one sending mail,
  checks again where it acts.

A job's service takes the area's one `connectedaccount.Service` where it
needs a token. Each is built whatever the settings: it refuses with
`provider.ErrNotConfigured` what needs Gmail while Gmail is not
offered, and `mailjobs.Register` registers the jobs that call Gmail only
while `Service.Offers` is true for Gmail. The worker listens to
`amplop.google` only while `Service.Offers` is true for Gmail, so a job
on that queue needs no listen of its own.

The `mailsync.Connector` methods back off Gmail's rate limits
themselves, as [What holds for every
connector](internal/mail/provider/README.md#what-holds-for-every-connector)
says.

Keep the token out of a step's output: DBOS saves outputs in the
database. JSON refuses to encode an `AccessToken`, and it prints as a
placeholder, so a slip shows nothing, but a step should return what
later steps need, never the token.
