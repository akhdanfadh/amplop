# Measuring amplop

What a measurement of amplop needs: a stack filled with made-up mail, always the same for the same numbers, a load of members who read and search it, and a record of each run that says what it ran on.

- `compose.yaml` turns a stack of [`deploy/compose.yaml`](../deploy/compose.yaml) into one to measure: it closes the stack's networks, puts a proxy of its own (`caddy/Caddyfile`) in place of the bundled one, and adds a Google emulator, k6, which sends the load, and the seeding tool, `amplop-seed`.
- `Dockerfile` builds that tool.
  Its code is in `backend/cmd/amplop-seed` and `backend/internal/seed`; no release holds it.
- `run.sh` measures: it asks the database with `index.sql` whether the search index is ready, sends the load of `run.js`, asks with `jobs.sql` what amplop's jobs did meanwhile, and prints the whole record.
- `rebuild.sh` measures one rebuild of the search index: it asks the database with `index.sql` whether a job still writes to the index, asks with `rebuild.sql` how the rebuild goes, and prints the whole record.
- `stack.sh` holds how these scripts ask the database and Meilisearch.
- `emulate.config.mjs` is the emulator's mail, which syncs into a second account of each member during a run.
- `fetch-enron.sh` downloads the mail whose words the tool uses.
- `commit.sh` prints the checkout's commit, for the builds and for a record.
- `record-head.sh` prints the head of a record, for `run.sh`, `rebuild.sh`, and any other measurement.

## The mail

`amplop-seed fill` makes members, a Gmail account for each, and their messages, with conversations, labels, unread mail, HTML, and attachments.
What it makes of each, and which study each share rests on or why amplop picked it, is in [`mix.go`](../backend/internal/seed/mix.go).
The same numbers give the same mail on every machine, on any day, so two runs can be compared.

- `--size target` makes the size amplop is built for.
- `--size laptop` makes as many members with far less mail each, to try a measurement on any machine first.
- `--size try` makes the least that has mail of every kind, of made-up words: to try the files here, never for a record, since a search index of such words is not as large as one of real mail.
  It needs no archive, but the tool's service mounts one: with none downloaded, put `AMPLOP_SEED_ARCHIVE=/dev/null` before each command that runs the tool, `change-mail` too.
- `--members 2 --messages 30000 --gigabytes 3` makes other numbers, the last two for each member; it takes all three options.

`sizes` in [`main.go`](../backend/cmd/amplop-seed/main.go) holds the numbers of the first three.
Content is counted before amplop compresses it.

The words of the others come from the [Enron mail](https://www.cs.cmu.edu/~enron/), a company's mail that a public investigation published: a search index is only as large as real words make it.
It is real people's mail, and its page asks: "please be sensitive to the privacy of the people involved".
The tool takes subjects and message text, and makes up every sender and recipient.
An attached table holds words of that mail too; every other attachment is made-up bytes.
Those words, in a message or a table, still name people, with their addresses and phone numbers, and a seeded stack shows them to whoever has the members' password.
Never put any of them in the repository, an issue, or a record.

## Fill a stack

The machine needs what [self-hosting](../deploy/README.md#what-you-need) asks of Docker, and jq.
It must run no other amplop: `deploy/compose.yaml`'s fixed subnets allow one stack at a time.
Take another one down first with `docker compose down` in its folder, never with `-v`, which deletes its mail.
A measurement has its own project name, `amplop-measure`, so its volumes and images are never the other's.

1. Copy `deploy/.env.example` to `deploy/.env.measure`, which git ignores, and fill it in as a [trial on localhost](../deploy/README.md#a-trial-on-localhost) does, without its `COMPOSE_PROJECT_NAME`.
   `compose.yaml` sets the stack's address and its Google client itself.
2. In the repository's root, name the files, once for the shell.
   Every command below then works on the measurement's stack:

   ```sh
   export COMPOSE_FILE=deploy/compose.yaml:measure/compose.yaml COMPOSE_ENV_FILES=deploy/.env.measure
   ```

3. Download the archive, 443 MB, into `~/.cache/amplop`.
   Run again after a stop, it goes on:

   ```sh
   measure/fetch-enron.sh
   ```

4. Build the images, then make the mail.
   The tool also creates the database's tables.
   `run` alone builds the tool's image only when there is none, so it would use an older one.
   The commit goes into the tool, and onto amplop's image as a label that a record reads.
   Always name it in both commands: `run` builds amplop's image again, and the label would be lost.
   A value left in the shell would name an old commit on new code.

   ```sh
   AMPLOP_SEED_COMMIT=$(measure/commit.sh) docker compose build seed google-emulator
   AMPLOP_SEED_COMMIT=$(measure/commit.sh) docker compose run --rm seed fill --size laptop
   ```

5. Start amplop, only now: an account is marked as needing a reconnect just after it is made, and a sync that started in between would fail.
   Then build the search index, which the tool leaves empty:

   ```sh
   docker compose up -d --wait
   docker compose exec -T amplop amplop rebuild-search
   ```

   If the first command fails, or does not return, see [When amplop is not ready](../deploy/README.md#when-amplop-is-not-ready).

A seeding that was stopped goes on when the same command runs again.
The tool first updates the tables of whatever database it is given, as amplop does when it starts.
After that it writes only to a new stack or to its own mail: it refuses a database with members it did not make, and other numbers than the stack's.
Only one run works on a stack at a time: a second one is refused until the first has ended.

How long a seeding takes and what it leaves on the disk, on an Intel N100 with 4 cores and 16 GB of memory:

| | Time, the archive included | Content | Database | Commit and date |
|---|---|---|---|---|
| `--size laptop` | 51 seconds | 0.7 GB | 0.13 GB | amplop at `40a70308`, 28 Dec 2026 |
| `--size target` | 1 hour 9 minutes | 34 GB | 2.0 GB | amplop at `40a70308`, 28 Dec 2026 |

At the target the disk sets the time: the tool and PostgreSQL together used less than one of the four cores.
Five other containers, nearly idle, ran beside both seedings.
The search index comes on top, once `rebuild-search` has built it.

To build the stack again from another commit, e.g. to compare two, run the build of step 4 again, then `docker compose up -d --wait`, as in step 5; the mail stays.
Never run `deploy/upgrade.sh` on a measurement's stack: it moves the name `amplop:local`, so it would replace the image of the amplop installed on the machine.

When you are done, delete the stack with its mail, from the repository's root.
The command names the files itself, so that it never means another stack, e.g. in a new shell without the variables of step 2:

```sh
docker compose -f deploy/compose.yaml -f measure/compose.yaml --env-file deploy/.env.measure --profile '*' down -v --remove-orphans
```

When it says that a volume is "still in use", run it again: the container of a load that was interrupted was still going.

On a development stack, `make seed SEED="fill --size laptop"` does steps 3 and 4 on the services of `make services-start`; `make dev` then starts amplop.
It downloads the archive for every size, `try` too.
To seed it again, wipe the stack and start it, both with the same `ENV_FILE`.
The same numbers then replace the old mail's files; for other numbers, the tool asks for the content folder to be deleted too.

## Use the stack

A browser on the same machine opens it at `https://localhost:8443`, once you accept the certificate, which is from the proxy's own authority.
On another machine, forward the port first: `ssh -L 8443:127.0.0.1:8443 <machine>`.
Nothing you do there reaches anyone: amplop's networks have no way to the internet or to the machine, so it can't send mail even through a real mail server you enter.

The members are `member1@amplop.example`, `member2@amplop.example`, and so on, all with one password.
`fill` prints it at its end, and it stays in the content folder, in the file `seed-password`:

```sh
docker compose cp amplop:/var/lib/amplop/content/seed-password - | tar -xOf -
```

There is no administrator: `/setup` makes one, with the setup token, as on any new amplop.
You may add members of your own.

Each seeded account shows that it needs a reconnect, so amplop never syncs it and nothing can be sent from it: its token is a placeholder that no key opens, and a start asks for no key of an account that needs a reconnect.

`seed.json`, beside the password, holds the facts of the mail: its numbers and dates, the members' addresses, when it was last changed, the commit of the tool that makes it, and a checksum of all of the mail as its last change leaves it.
Two stacks with the same checksum hold the same mail, unless one was stopped on the way or had a backup put back since.
[`facts.go`](../backend/internal/seed/facts.go) says what each field means.
A backup made as the self-hosting guide says holds neither file, so a stack restored onto new volumes has no facts and no saved password.

`amplop-seed change-mail` changes every message, for a measurement of what a change costs, e.g. of a rebuild that finds no message as it was.
The search index still holds the mail as it was, so rebuild it before a run.
`docker compose run` builds amplop's image again, so name the commit here too:

```sh
AMPLOP_SEED_COMMIT=$(measure/commit.sh) docker compose run --rm seed change-mail
docker compose exec -T amplop amplop rebuild-search
```

It turns around the words of each line of every message's text and adds a word to its subject, and keeps each message's ID and the size of each of its parts.
Stopped, it goes on when it runs again; until it ends, `fill` and `record-head.sh` refuse the stack.

## Run the measurement

Five members use amplop at once: they open lists and messages, and search, while mail syncs into a second account of each.
The comments in `run.js` say what is opened and searched for, how often, and why; `run.sh` holds how long a run takes, and its limits.

A run fails when fewer than 95 of 100 requests of one kind answer within its limit, each kind counted apart, or when anything goes wrong: one answer that is not the expected one, a part of the load that was not sent, an account that stopped syncing, or a background job that ended in an error.
A failed run prints its record too, with the reason, once its load ran to its end and the stack answered the questions after it.

1. Fill a stack at `--size laptop` or `--size target`, as above.
2. For the time of the daily sweep of the content folder, let the stack stand until the first 02:00 UTC that is over 24 hours after its mail was made or changed: a sweep checks only files that old.
   Without one, the record says that the sweep is not measured.
3. Stop everything else on the machine, other containers and heavy programs.
4. Start the run, well clear of 02:00 to 04:00 UTC, when amplop's nightly work would run beside the load:

   ```sh
   mkdir -p measure/records
   measure/run.sh "Lists and searches at the laptop size" > measure/records/2027-01-10-lists-and-searches-laptop.md
   ```

`run.sh` starts nothing on a stack that is not ready, and says what to do.
A run connects the second accounts anew, so their mail syncs again each time.
It is refused while search still catches up with an earlier run's mail.
Search falls behind only once the texts of that mail are fetched, some minutes after the accounts were connected: wait about a quarter of an hour after a whole run, while right after a quick one the next starts.
At the laptop size, on 4 cores, search caught up 11 minutes after a whole run (December 2026); [#278](https://github.com/akhdanfadh/amplop/issues/278) is about how far it falls behind.

`measure/run.sh --quick "Try"` runs the same for a shorter time and holds no time limit: to try the files, never for a record.
`make check-measure` does so on a stack of its own at `--size try`, and [CONTRIBUTING.md](../CONTRIBUTING.md#make) says when to run it; no other stack of `deploy/compose.yaml` may be up.

A record is a Markdown file, `records/<date>-<what>.md`, which `run.sh` or `rebuild.sh` prints whole, its head included; add below it what the numbers mean.
It is never edited afterwards: a new run gets a new record.
Records are public, so the head names no container and not the machine; keep the rest of the record so too, with no text of the mail.

- "amplop built from" is the commit step 4 of the filling put on amplop's image, and "Measured with the files of" the one of the folder the script ran in: for a record, the two are the same, and neither ends in `-dirty`.
- "Also running" shows whether step 3 was done: it should count 0 other containers, with a low load average.
- The search index's size in the head is the one before the measurement.
  In a record of `run.sh` that is a rebuilt index; in one of `rebuild.sh` it is the index the rebuild found, and the row "Search index on the disk" has the size after it too.
  On a stack that had a run before, it holds the second accounts' mail too: one run took it from 272 MB to 514 MB at the laptop size (December 2026).
  An index that amplop filled message by message, as a real one is, took over twice as much of the disk at the laptop size, and answered as fast (Meilisearch 1.56.1, December 2026).
  Both were measured before `deploy/compose.yaml` set `MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE`, and not again since.

### Measure something else

`rebuild.sh` rebuilds the search index once and prints the record of it.
Start it as steps 1, 3, and 4 above say, with this command in place of the one there:

```sh
measure/rebuild.sh "Rebuild of an empty index at the laptop size" > measure/records/2027-01-10-rebuild-empty-laptop.md
```

What the index holds before decides what is measured, so the title says it:

- An empty index: run it in place of the plain `rebuild-search` when you [fill a stack](#fill-a-stack).
- Nothing changed, as on most nights: run it again.
- Every message changed: run it after `change-mail`.

Before you publish the record of a rebuild, read what `rebuild-search` printed, at its end: it can hold an error of Docker's, with a path or a container's ID.

To measure a server with less memory than the machine has, run the stack in a virtual machine of that size, with its disk opened without the host's cache, `cache=none` in QEMU.
With the cache, the host's memory holds the files the small server has no room for, and the numbers are too good.
A memory limit on the containers is no such server either: when memory runs out, Linux then picks among one container's processes, not among all.
Write below the record that the machine is virtual and how its disk is opened: the head cannot tell.

`record-head.sh` alone makes the head of any other record, e.g. of a backup's time.
Run it before the measurement, once the stack is at rest and everything else on the machine is stopped, and put your own tables below what it prints:

```sh
measure/record-head.sh "A backup at the laptop size" > measure/records/2027-01-10-backup-laptop.md
```

### When to measure

At the target size, before the first release, and before each later one that changes how mail is stored, listed, or searched, or moves to another version of PostgreSQL or Meilisearch.
Never on a schedule: a run needs a small machine for itself, and hours to fill the stack first.
Compare two records only of the same machine and the same mail, which have the same checksum.

### The disk a run needs

The target takes about 57 GB beside the images: the content and the database in the table [above](#fill-a-stack), the archive, and the search index.
The index took 20 GB of it after `rebuild-search` (Meilisearch 1.60.2, December 2026), over half of it free space that Meilisearch keeps in its files.
The first run on a stack adds about 0.3 GB, most of it in the search index: the mail that syncs into the second accounts.
A later run disconnects those accounts and syncs the same mail again.
