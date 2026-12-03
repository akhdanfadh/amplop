# Contributing

How work is tracked, and how to set up a development machine and change
amplop. The Go server is
described in `backend/README.md`, the browser app in `web/README.md`.
`AGENTS.md` lists the repository's rules for code, comments, the API
contract, and docs, for people and coding agents alike.

## Requirements

- Go, at the version `backend/go.mod` names or newer
- pnpm, which downloads the pinned pnpm and Node.js versions itself
- Docker, for PostgreSQL, Mailpit, Meilisearch, SeaweedFS, the Google
  emulator, and the Go tests that start their own copies of them
- A C compiler, e.g. gcc, for SQLC, which `make generate` and
  `make check` run
- GNU Make
- [jq](https://jqlang.org), for a test `make check` runs

## Quick start

From the repository root:

```sh
make services-start  # Docker services, listed below; creates .env
make db-migrate      # create the tables
make dev             # Go on 127.0.0.1:8080, the web app on localhost:5173
```

`make services-start` runs PostgreSQL, Mailpit, Meilisearch, SeaweedFS,
and the Google emulator. Open `http://localhost:5173`. Ctrl+C stops the
servers; `make services-stop` stops the Docker services and keeps their
data.

To create the first administrator, follow
[First administrator setup](backend/README.md#first-administrator-setup),
then open `http://localhost:5173/setup`. After setup, sign in at
`http://localhost:5173/sign-in`.

## How work is tracked

Until the first release, issues and pull requests come from the
maintainer only: the code is still changing shape, and a change written
against today's layout may not fit next week's. Everything else starts
in [Discussions](https://github.com/akhdanfadh/amplop/discussions):

- [Q&A](https://github.com/akhdanfadh/amplop/discussions/categories/q-a):
  how to install, run, or use amplop.
- [Ideas](https://github.com/akhdanfadh/amplop/discussions/categories/ideas):
  something amplop should do.
- [Bug reports](https://github.com/akhdanfadh/amplop/discussions/categories/bug-reports):
  something that works wrongly. A confirmed report becomes an issue.

A vulnerability is reported privately, as [SECURITY.md](SECURITY.md)
describes.

An issue is work that is ready to start. It states the problem, the
goal, and when it counts as done, and it carries one of four labels:

- `feature`: a member, an operator, or an API client sees a difference.
- `bug`: something works wrongly.
- `task`: work nobody using amplop sees, e.g. a refactor, tests,
  tooling, or a measurement.
- `upgrade`: a dependency to upgrade by hand, opened and closed by the
  weekly run ([Dependency updates](#dependency-updates)).

An issue's status, from Backlog to Done, is GitHub's own. GitHub moves
it when a pull request that names the issue opens, is marked ready for
review, and merges, so a pull request's description says which issue it
closes, e.g. `Closes #123`. The
[roadmap](https://github.com/users/akhdanfadh/projects/2) shows every
issue with its status, beside the ideas that are not issues yet.

## Branches

Development happens on `dev`, and pull requests target it. `main` will
hold the latest release once there is one.

## The name

Write amplop in lowercase, even at the start of a sentence, in docs,
comments, and the interface alike. Code identifiers, environment
variables, header names, recorded fixtures, and test data that exercises
letter case keep their own spelling.

## Make

The `Makefile` runs every command in these files from the repository
root. Run `make` to list them, e.g. `make services-start`,
`make db-migrate`, then `make dev` for the Go server, its background
worker, and the web app together. `make check` runs what a commit must
pass. `make check-backend` and `make check-web` run the Go half and the web
half of it, each without its linters; `make check-backend-race` runs
`check-backend` with the Go tests under Go's race detector, which
reports two goroutines touching the same memory, and
`make test-backend-race` runs those tests alone; `make check` leaves both
out because the detector makes the tests much slower
([Checks](backend/README.md#checks)). `make check-deploy` tests
`deploy/upgrade.sh`'s order and rollbacks, `make check-versions` that
each rule of `make lint`'s version check still fails on its drift,
`make check-api` that its API check picks the right release and catches
each kind of change, `make check-upgrades` each rule of the weekly run's
upgrade issues, and `make check-fuzz-corpus` its fuzz corpus download,
with [bats](https://github.com/bats-core/bats-core),
which `npx` fetches on a machine's first run. `make check-app` builds the
image, starts it with `deploy/compose.yaml` as a stack of its own, and
walks the first administrator's setup, two-factor setup, and the inbox
in Chromium, failing on anything the browser blocks; `make check` leaves
it out, since it takes minutes. `make lint` runs the linters alone,
checks that versions which must match do, e.g. pnpm's in the Dockerfiles
and the `package.json` files, and compares the API with the last
release's; its first run builds golangci-lint and go-arch-lint, and
oasdiff once a release exists. `make check` also fails when generated
code, e.g. `api/generated/openapi.json`, is out of date with its source,
and names the command that updates it. The weekly run's checks
([Checks on GitHub](#checks-on-github)) run on a laptop too:
`make audit`, `make fuzz-backend FUZZTIME=30s`, and `make upgrades`,
which only prints the issues it would open, edit, reopen, and close.
Commands that need `.env` copy it from `.env.example` when it is missing.
The web app's component tests and `make check-app` run in Playwright's
Chromium, installed once per machine as `web/README.md`, "Checks and
tests", says.

## Checks on GitHub

Every pull request and every push to `dev` runs jobs on GitHub, side by
side, each named after the `make` target it runs: `lint`,
`check-backend-race`, `check-web`, and `check-app`. `make <job>` repeats
a red job on a machine with Docker. A new push to a pull request cancels
its older run.

The goal is 15 minutes for the slowest job, on GitHub's standard
runner. A slower check is a bug to fix. Each job is stopped at 30
minutes, which catches a hang. If the Go job misses the goal, look first
at the cost of hashing passwords in tests, where most of the race
detector's extra time is expected to go; if that is not enough, pull
requests run the Go tests without the race detector and the run on
`dev` keeps it. Running a package's tests in parallel (`t.Parallel`) is
the last step, taken only if the goal is still missed. If `check-app`
is the slowest job, or misses the goal, it moves from pull requests to
the run on `dev`.

Every Sunday evening (UTC) the weekly run
(`.github/workflows/weekly.yml`) checks what can break with no change of
ours. Its `checks` job runs the jobs above again, every Go test
included; the others are named after the `make` target they run:
`audit-backend` and `audit-web` (known vulnerabilities in the
dependencies), `fuzz-backend` (the HTML sanitizer fed generated input,
starting from the inputs the newest run kept), and `upgrades` (the issues
in [Dependency updates](#dependency-updates)). A failed scheduled run is
listed in the repository's Actions tab, and GitHub notifies the
workflow's creator of it, or whoever last changed its schedule or
enabled it again. A red job is fixed like a red pull request. A red job
with nothing to fix, e.g. a registry or GitHub outage, is run again from
the run's page. Running a job again is safe: `upgrades` brings the issues
to what the versions say, however far an earlier run got.

A known vulnerability with a fixed version is fixed by upgrading the
package in a pull request: `pnpm audit` prints the patched versions, and
govulncheck the version under "Fixed in". One with no fixed version yet:
in an npm folder, its GHSA ID goes under `audit.ignore` in that folder's
`pnpm-workspace.yaml`, with a comment saying why and an issue that
tracks it. govulncheck cannot silence one, so a Go advisory gets an
issue and a decision: stop calling the vulnerable code, or wait for the
fix.

A fuzz failure keeps its input in the run's `fuzz-failure` artifact.
With the run's ID, the number at the end of its page's address,
`gh run download <run id> -n fuzz-failure -D backend/internal/messagecontent/testdata/fuzz`
puts it where `go test` replays it, and the file is committed with the
fix.

`gh workflow run weekly.yml` starts a run by hand on `dev`, which writes
the issues as the schedule does; a run of another branch's copy
(`--ref`) only prints them. GitHub switches the schedule off after 60
days with no activity in the repository; `gh workflow enable weekly.yml`
turns it back on.

## Dependency updates

Dependabot opens pull requests that update the workflows' actions, the
base images and Compose services, the Go modules, and the npm packages,
a group of dependencies to each pull request. `.github/dependabot.yml`
sets when it runs, how long a release waits, the groups, and what it
skips, with the reason for each skip. What it skips, the majors, and the
tools the `Makefile` pins are upgraded by hand. While a newer version of
one is out, the weekly run keeps an issue labelled `upgrade` open for
it, and closes the issue at its first run after the upgrade merges: one
for each skipped dependency, each major of the npm packages, the images,
the GitHub Actions, and the `Makefile`'s Go tools, and each newer
version of those tools (`scripts/check-upgrades.mjs` has the details).
Closing one as not planned or as a duplicate silences it for a time,
which `silenced` in `scripts/check-upgrades.mjs` sets out.

An image's newer versions are found among its tags of the pinned tag's
shape, e.g. `18.6-trixie`, so an image that stops publishing that shape,
as when Debian moves on from trixie, gets no issue. At each Debian
release, check the images' tags by hand.

A red pull request is a notice to finish it: push the fix onto its
branch and merge it within the week. When anything newer is out, the
next run closes the pull request and opens a new one, and a fix pushed
onto the old one does not carry over. To leave one dependency for later
instead, comment `@dependabot ignore <name>` on the pull request. That
closes the whole group's pull request, so the group's other updates
wait for the next scheduled run, which leaves the dependency out until
`@dependabot unignore <name>`.

## Local services

PostgreSQL, Mailpit, Meilisearch, SeaweedFS, and a Google emulator run in
Docker Compose (`compose.yaml`). From the repository root, create your
local settings once, then start them in the background:

```sh
cp .env.example .env
docker compose up -d --wait --build
```

`--wait` returns once PostgreSQL accepts connections on `127.0.0.1:5432`
(`AMPLOP_POSTGRES_PORT` in `.env`) and the others are ready. `--build`
builds the emulator's image the first time, which downloads emulate from
npm, and again after `google-emulator/` changes. PostgreSQL's,
Meilisearch's, and SeaweedFS's data live in Docker volumes and survive
`docker compose down`. To delete them and start empty, e.g. after
changing the user or password in `.env`, run `docker compose down -v`. A
`.env` from before Meilisearch lacks `AMPLOP_MEILISEARCH_KEY` and
`AMPLOP_MEILISEARCH_URL`: Compose then stops with an error naming the key,
and the worker with one naming the URL. Copy both lines from
`.env.example`.

SeaweedFS holds message content and answers on `127.0.0.1:8333`
(`AMPLOP_SEAWEEDFS_PORT`); [Message content
store](backend/README.md#message-content-store) explains its settings. A
`.env` from before it lacks the `AMPLOP_S3_*` settings, which Compose,
serve, and the worker need: Compose stops with an error naming a key.
Copy them, and `AMPLOP_SEAWEEDFS_PORT`, from `.env.example`.

Mailpit catches mail sent to `127.0.0.1:1025` (`AMPLOP_MAILPIT_SMTP_PORT`)
and shows it at `http://localhost:8025` (`AMPLOP_MAILPIT_WEB_PORT`). It deletes
its messages when it stops. To send amplop's test message there, see
[System email](backend/README.md#system-email).

The Google emulator stands in for Google's sign-in and Gmail at
`http://127.0.0.1:4000` (`AMPLOP_GOOGLE_EMULATOR_PORT`), so connecting a
Gmail account works without a Google project. Its seeded mailboxes and
what it lacks are in [Google emulator](backend/README.md#google-emulator).
A `.env` made before it existed lacks the `AMPLOP_GOOGLE_*` lines; copy
them from `.env.example`.

To try real Gmail instead, create a Google client as
[Connecting Gmail](deploy/README.md#connecting-gmail) says, with
`http://localhost:5173/api/v0/connected-accounts/google/callback` as its
redirect URI; Google allows plain http on localhost. Use a client of its
own, never a deployment's, as
[What Google limits](deploy/README.md#what-google-limits) explains.
Leaving the app in Testing is enough for development, with yourself as a
test user, but Google then ends its refresh tokens after seven days. In
`.env`, set `AMPLOP_GOOGLE_CLIENT_ID` and `AMPLOP_GOOGLE_CLIENT_SECRET` to
the client's and empty `AMPLOP_GOOGLE_BASE_URL`. Google sends the browser
back to `localhost:5173`, so on a remote development machine, browse
through an SSH tunnel from your own computer:
`ssh -N -L 5173:localhost:5173 <user>@<machine>`.

Meilisearch holds the search index on `127.0.0.1:7700`
(`AMPLOP_MEILISEARCH_PORT`). Its web dashboard at `http://localhost:7700`
asks for `AMPLOP_MEILISEARCH_KEY` and shows what the index holds, one
Meilisearch index per member, e.g. `messages_1`. The
index is rebuilt from PostgreSQL and stored message text rather than
kept, so losing its volume costs nothing but the rebuild: with the
worker running, `go -C backend run ./cmd/amplop search rebuild` rebuilds
it, and the worker does so itself every night ([Rebuilding the
index](backend/README.md#rebuilding-the-index)). Each Meilisearch version gets a new volume,
since a version refuses to open another's data, so after
`compose.yaml` moves to a new version the old volume stays behind;
`docker volume ls` lists it, e.g. `amplop_meilisearch-1.56.1`, and
`docker volume rm` deletes it.

### Gmail fixtures

Tests read Gmail's answers from fixtures in
`backend/internal/google/testdata`; those in `recorded` are real answers.
Record them only from a Gmail account made for testing, never a personal
mailbox, on a trial stack with that account connected, and fetch only the
messages made for the purpose:

1. Write the message as raw MIME and put it into that account with
   Gmail's `messages.insert`, which the connected account's permission
   allows. It arrives as received mail without being sent anywhere.
2. Fetch it with `messages.get` in `format=full`, and any part it sends by
   `attachmentId` with `messages.attachments.get`.
3. Replace the message and thread IDs, the account's address, the Google
   Cloud project number in the `Received` field, and every
   `attachmentId`, and save the answer under `recorded`.
4. Add a case to `receivedpart_test.go` saying what the answer shows.

[Message parts](backend/README.md#message-parts) lists what the
recordings showed about Gmail.

## Changing the API

The Go code defines the API. A change to an operation, e.g. a renamed
field, reaches the browser app through generated code: Go writes
`api/generated/openapi.json`, and the web client is generated from it.
Regenerate both and commit them with the Go change:

```sh
make generate   # SQLC code, then the OpenAPI document, then the web client
make check      # web code that still uses the old field fails here
```

Never edit generated code by hand; the next `make generate` overwrites it.

`make lint` compares `api/generated/openapi.json` with the last
release's and fails on a change that may break a client built against
it. A flagged change meant to be made goes in
`api/accepted-changes.md` with its reason, if that file's header allows
it.
