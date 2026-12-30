# Contributing

How work is tracked, and how to set up a development machine and change
amplop. The Go server is
described in `backend/README.md`, the browser app in `web/README.md`,
and the rules for writing web code and its tests in `web/AGENTS.md`.
`AGENTS.md` lists the repository's rules for code, comments, the API
contract, and docs, for people and coding agents alike.

## Requirements

- Go, at the version `backend/go.mod` names or newer
- pnpm, which downloads the pinned pnpm and Node.js versions itself
- Docker, for PostgreSQL, Mailpit, Meilisearch, the Google emulator, the
  Go tests that start their own copies of them, ShellCheck, which
  `make lint` runs, and, on Linux, the browser that the web's tests and
  `make check-app` run in
- A C compiler, e.g. gcc, for SQLC, which `make generate` and
  `make check` run, and for the query files' check `make lint` runs
- GNU Make
- [curl](https://curl.se) 7.84 or newer, for `make check-app`,
  `make check-upgrade`, `make check-upgrade-file`,
  `make check-oldest-file`, and `make check-image`
- [jq](https://jqlang.org), for tests `make check` runs, for
  `make services-wipe-search`, and for `make check-app`,
  `make check-upgrade`, `make check-upgrade-file`,
  `make check-oldest-file`, `make check-image`, `make push-image`, and
  `make check-measure`

## Quick start

From the repository root:

```sh
make services-start  # Docker services, listed below; creates .env
make db-migrate      # create the tables
make dev             # Go on 127.0.0.1:8080, the web app on localhost:5173
```

`make services-start` runs PostgreSQL, Mailpit, Meilisearch, and the
Google emulator. Open `http://localhost:5173`. Ctrl+C stops the
servers; `make services-stop` stops the Docker services and keeps their
data.

To create the first administrator:

1. Generate a token with `openssl rand -base64 32`.
2. Set `AMPLOP_SETUP_TOKEN` in `.env` to it, then restart `make dev`.
3. Open `http://localhost:5173/setup`, and enter the token, an email
   address, and a password.
4. Remove the token from `.env` and restart `make dev`.

After setup, sign in at `http://localhost:5173/sign-in`. To recover an
administrator in the local database, run this from the repository root;
the parentheses keep `.env`'s secrets out of your shell:

```sh
(set -a; . ./.env; set +a; go -C backend run ./cmd/amplop recover-admin admin@example.com)
```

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
goal, and when it counts as done, and it carries one of three labels:

- `feature`: a member, an operator, or an API client sees a difference.
- `bug`: something works wrongly.
- `task`: work nobody using amplop sees, e.g. a refactor, tests,
  tooling, or a measurement.

Renovate's Dependency Dashboard, the bot's own issue, carries none
([Dependency updates](#dependency-updates)).

An issue's status, from Backlog to Done, is GitHub's own. GitHub moves
it when a pull request that names the issue opens, is marked ready for
review, and merges, so a pull request's description says which issue it
closes, e.g. `Closes #123`. The
[roadmap](https://github.com/users/akhdanfadh/projects/2) shows every
issue with its status, beside the ideas that are not issues yet.

## Branches

Development happens on `dev`, and pull requests target it. `main` will
hold the latest release once there is one.

`git blame` can pass over the commits `.git-blame-ignore-revs` lists,
e.g. the one that turned the web's comments into doc comments. GitHub's
blame view does by itself; for `git blame`, run this once in your clone
(Git 2.52 or newer; `:(optional)` keeps `git blame` working in a
checkout from before the file):

```sh
git config blame.ignoreRevsFile ':(optional).git-blame-ignore-revs'
```

## The name

Write amplop in lowercase, even at the start of a sentence, in docs,
comments, and the interface alike. Code identifiers, environment
variables, header names, recorded fixtures, and test data that exercises
letter case keep their own spelling.

## Make

The `Makefile` runs every command in these files from the repository
root. Run `make` to list them, e.g. `make services-start`,
`make db-migrate`, then `make dev` for the Go server, which runs the
background work too, and the web app together. `make check` runs what a commit must
pass. `make check-backend` and `make check-web` run the Go half and the web
half of it, each without its linters; `make check-backend-race` runs
`check-backend` with the Go tests under Go's race detector, which
reports two goroutines touching the same memory, and
`make test-backend-race` runs those tests alone; `make check` leaves both
out because the detector makes the tests much slower
([Checks](backend/README.md#checks)). `make check-scripts` tests the
shell scripts with [bats](https://github.com/bats-core/bats-core), which
`npx` fetches on a machine's first run: that each rule of `make lint`'s
version and pnpm policy checks still fails on what it guards against,
that its API check picks the right release and catches each kind of
change, that the check for out-of-date generated code fails for each
stale path a command writes, that its shell check reads every shell
file, that `make check-app`, `make check-upgrade`,
`make check-upgrade-file`, `make check-oldest-file`, and
`make check-measure` clean up after themselves, that a Compose file which
mounts a file an operator lacks is caught, what a newer `compose.yaml` of
one major may not take away or newly require, which files and images
`make check-upgrade-file` and `make check-oldest-file` run, the weekly
run's fuzz corpus download, that the name of
GitHub's saved Go files changes with each file the Go tests read outside
`backend/`, when the web tests' browser image is pulled, that a
shard of the web tests runs alone, which Dockerfile and name `make image`
builds with, what `make push-image` refuses and prints, that it and
`make check-image` clean up after themselves or say what they could not
remove, that each `make services-` target acts only on the stack its
settings file names, and which of its volumes each deletes, that Make
refuses a settings file that isn't there, that it gives each stack a
content folder of its own, how the seeding tool is run, the download of
its archive, the commit and the head of a measurement's record, and what
the measuring run does with each outcome; the `Makefile` says how to run
one file alone.
`make check-app` builds the image, starts it from the operator's files
alone, in an empty folder, as a stack of its own, runs the smoke test
`scripts/smoke-test.sh` on it, and walks the first
administrator's setup, two-factor setup, and every page that needs no
mail or maintenance in Chromium, failing on anything the browser blocks.
`make check-upgrade` upgrades such stacks to an image with one more
migration: in one command, with the database updated first, and with
several copies replaced one at a time. It fails when a request during an
upgrade is not answered as the [self-hosting guide](docker/README.md)
says, or when amplop's container does not read `starting` until amplop
serves. `make check-upgrade-file` holds the promises a release's
`compose.yaml` makes to whoever upgrades within one major. It compares
an older file with a newer one, and upgrades a stack that has an
operator's settings and override file from the one to the other. It
fails when the newer file lacks a service or a setting the older one
has, or changes the project's name, a service's profiles, a volume's
definition, which volume or folder of it is mounted where, or a
published port or its default. It also fails when the newer file needs a
setting the older `example.env` lacks, or mounts a file an operator does
not have, or when the override no longer applies, or the settings or the
database is not the one from before. Then it goes back to the older
amplop as the guide says, which must serve again.
`make check-oldest-file` runs the newer amplop alone under the oldest
file of its major, beside the PostgreSQL and Meilisearch that file
starts. Both run the smoke test after each move. With no argument the
checkout's own file and images stand in; the `Makefile` says how to give
them a release's.
`make check-image` runs `scripts/build-image.sh`, as
`make push-image` does, against a registry of its own on this machine: it
builds the image for amd64 and arm64, and fails unless the image has no
tag, its labels, and a program for each of the two. It starts only the one
for the machine's own type, which must log its version. `make check` leaves
these five out, from `make check-app` on, since they build images and take
minutes.
`make check-measure` tries the files that measure amplop, with the
smallest whole run on a stack of its own: the seeding, the Google
emulator, the load, and its record, and that the stack reaches neither
the internet nor the machine. No pull request does a whole measuring run,
so whoever changes `measure/`, `google-emulator/`, or
`docker/compose.yaml` runs it first; it takes a few minutes.
`make seed` fills the development stack with made-up mail to measure on
([Measuring amplop](measure/README.md)). `make lint` runs the
linters alone, checks that versions, paths, and PostgreSQL's and
Meilisearch's settings which must match do, e.g. Go's version in the
Dockerfile and `backend/go.mod`, that no step of the image's build needs
an emulator, that `docker/compose.yaml` names amplop at one exact version
and builds nothing, that GitHub's web jobs together run every test file,
checks that no pnpm project weakens
pnpm's 7-day wait or trust policy, compares the API with the last
release's, checks the
GitHub workflows (`make lint-workflows`), checks which query file may
write or name which table and that SQL names a collation where it
changes case, checks that every file starting with `#!` is executable
(`make lint-scripts`), and checks the shell files with
[ShellCheck](https://www.shellcheck.net) (`make lint-shell`); its first
run builds golangci-lint, go-arch-lint, and jactionlint, pulls
ShellCheck's image, and builds oasdiff once a release exists.
`make check` also fails when generated
code, e.g. `api/generated/openapi.json`, is out of date with its source,
and names the command that updates it. The weekly run's checks
([Checks on GitHub](#checks-on-github)) run on a laptop too:
`make audit` and `make fuzz-backend FUZZTIME=30s`. `make renovate` prints
the dependency updates Renovate would propose
([Dependency updates](#dependency-updates)).
Commands that need `.env` copy it from `.env.example` when it is missing.
The web app's component tests and `make check-app` run in Playwright's
Chromium, set up as `web/README.md`, "Checks and tests", says.

## Checks on GitHub

Every pull request and every push to `dev` runs jobs on GitHub, side by
side, each named after the `make` target it runs: `lint`,
`check-backend-race`, `check-web`, `check-app`, `check-upgrade`,
`check-upgrade-file`, `check-oldest-file`, and `check-image`.
`check-web` is several jobs, each with a part of the web's test files,
e.g. `check-web (2/3)`. `make <job>` repeats a red job on a machine with
Docker; `make check-web WEB_SHARD=2/3` repeats that one alone, and without
`WEB_SHARD` it runs every web test. A new push to a pull request cancels
its older run. A last job, `checks-passed`, passes
only when every job before it passed, so `dev`'s ruleset requires only
that one check, and a pull request without it cannot merge. A new job in
`.github/workflows/checks.yml` is added to its `needs`, which `make lint`
checks, never to the ruleset.

A pull request need not be on the latest `dev` to merge. Pull requests
are tested apart, so after a batch of merges, e.g. Monday's Renovate
pull requests, the run on `dev` tests them together. GitHub emails a red
run on `dev` to whoever merged. It blocks nothing by itself, but every
new pull request then starts from a red `dev`, and running it again does
not help. Fix it with GitHub's Revert button on the merged pull request
the red run names, which opens a new pull request that goes through the
checks, or with a fix.

A workflow names each action by its tag, and
`.github/workflows/actions.lock`, written by `gh actions-lock`, pins it
to a commit. The repository's Actions settings refuse an action that is
not pinned, and run only GitHub's own actions and those on the
settings' allowed list, so a new action from anyone else is added there,
as `owner/name@*`, before its first run.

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

Every Sunday (UTC) the weekly run
(`.github/workflows/weekly.yml`) checks what can break with no change of
ours, and does what no pull request does: a whole measuring run. Its
`checks` job runs the jobs above again, every Go test included; the
others are named after the `make` target they run: `check-measure`
([Make](#make)), `audit-backend` and `audit-web` (known vulnerabilities
in the dependencies, Renovate's own included), and `fuzz-backend` (the
HTML sanitizer fed generated input, starting from the inputs the newest run
kept). A failed scheduled run is
listed in the repository's Actions tab, and GitHub notifies the
workflow's creator of it, or whoever last changed its schedule or
enabled it again. A red job is fixed like a red pull request. A red job
with nothing to fix, e.g. a registry or GitHub outage, is run again from
the run's page.

A known vulnerability with a fixed version is fixed by upgrading the
package in a pull request: `pnpm audit` prints the patched versions, and
govulncheck the version under "Fixed in". When govulncheck is red for
Go's standard library, the fix is a Go patch release, which Renovate
opens without a wait ([Dependency updates](#dependency-updates)): merge
it. One with no fixed version yet: in an npm folder, its GHSA
ID goes under `audit.ignore` in that folder's `pnpm-workspace.yaml`,
with a comment saying why and an issue that tracks it. In Renovate's own
folder, `.github/renovate`, an advisory that cannot reach amplop's use
of Renovate goes there too, with that reason and no issue; its entry is
deleted once Renovate's update moves past it. govulncheck cannot silence
one, so a Go advisory gets an issue and a decision: stop calling the
vulnerable code, or wait for the fix.

A fuzz failure keeps its input in the run's `fuzz-failure` artifact.
With the run's ID, the number at the end of its page's address,
`gh run download <run id> -n fuzz-failure -D backend/internal/mail/messagecontent/testdata/fuzz`
puts it where `go test` replays it, and the file is committed with the
fix.

`gh workflow run weekly.yml` starts a run by hand. GitHub switches a
schedule off after 60 days with no activity in the repository;
`gh workflow enable weekly.yml` and `gh workflow enable renovate.yml`
turn them back on.

## What a green check promises

A green pull request has passed what `make check`, `make check-app`,
`make check-upgrade`, `make check-upgrade-file`,
`make check-oldest-file`, and `make check-image` run ([Make](#make),
[Checks on GitHub](#checks-on-github)). Ranked by harm to a member, they
catch:

1. Mail lost or sent twice: job steps with a failure or a crash forced
   at the edge to Gmail, two copies of the server on one database, and
   storage tests on a real PostgreSQL.
2. A secret leaked: behaviour tested through real requests, lint rules
   on links, the message frame, and browser storage, and GitHub's push
   protection; a hijacked dependency: pnpm's 7-day wait on every
   `pnpm install` and `pnpm add` in a project with a
   `pnpm-workspace.yaml`, shortened only by a reviewed exception in that
   file, and pnpm's trust policy for npm packages.
3. A wrong answer or a broken contract: every answer of the server
   checked against the API spec, the web app tested against a fake
   server typed from it, and, from `/api/v1` on, the API check.
4. Everything else they run: the build, lint, races, the built image in
   Chromium, an upgrade of its containers, with an operator's own changes
   kept, and the image's build for amd64 and arm64, of which only the
   amd64 one is started.

A release adds checks of its own before it is published: upgrades and
going back, backups, each role, arm64, and the owner's try of the image
on a real mailbox.

Not checked: speed at the target size,
[measured by hand](measure/README.md); a seeding from the real archive,
which is 443 MB from another server, seen by whoever measures; whether a
pull request breaks a whole measuring run, which the weekly run then
finds; Gmail beyond what the emulator plays, tried by the owner at
each release; meaning shared by server and web, look and feel, and
assistive tools, left to review and a trial stack; whether a test would
notice a break; a pull request that changes the checks themselves (the
workflows, the `Makefile`, and the scripts and settings they run), whose
run follows its own change: review holds it; and code in Renovate's own
packages, which runs with a token that can merge to `dev` unreviewed:
Renovate's waits, its lockfile, and its own pull request hold it.

Not yet true: no release workflow exists, so no release check runs; and
there is no migration linter.

A red result means something is broken. Nothing retries by itself, at
any level: a retry would hide a test that fails by chance. A test that
fails with no cause in the code is a bug: it is fixed, or taken out of
the run with an issue, within 7 days. A run that is red because a
registry or GitHub was down is run again by hand from its page.

## Dependency updates

Renovate proposes updates as pull requests and keeps one issue, the
Dependency Dashboard, which lists every dependency it watches and every
update it has not opened. The repository's own GitHub App runs it
(`.github/workflows/renovate.yml`): every day (UTC), and within
minutes of a tick on the Dashboard. `.github/renovate.jsonc` sets what it
opens when, how long a release waits, the groups, and what waits for a
tick, with the reason beside each.

The App is `amplop-renovate`; its login, `amplop-renovate[bot]`, is the
one the workflow's `if:` names. Its client ID is the repository variable
`RENOVATE_CLIENT_ID`, and its private key is the secret
`RENOVATE_PRIVATE_KEY` of the environment `renovate`, which only runs of
`dev` may use. To rotate the key, generate a new one in the App's
settings, store it as that secret, run the workflow once
(`gh workflow run renovate.yml`), then delete the old key in the App's
settings. Security fixes need GitHub's Dependabot alerts on, in the
repository's security settings: Renovate reads that list.

On Sunday (UTC) it opens the week's pull requests. Updates that
rewrite one lockfile come as one pull request: `actions`
(`actions.lock`), `Go modules` (`go.sum`), `npm packages` (the pnpm
lockfiles, and the pnpm their devEngines name). So do two sets that
must name one version: Go's three, and Playwright's three, which rewrite
a lockfile of `npm packages` too (both below).
Renovate, the Node it runs on, and its pnpm come together, in one pull
request. Every other update comes alone, e.g. each image and each
`Makefile` tool. Renovate, GitHub's actions, and the `Makefile`'s tools
come monthly, on the first Sunday.

On other days it opens only what was ticked, a Go patch (below), and a
fix for a Dependabot alert once it is a day old. Until then the fix is
listed under Pending Status Checks, where a tick takes it now. pnpm
installs only versions 7 days old, so Renovate adds the fix's version to
the project's `minimumReleaseAgeExclude` in `pnpm-workspace.yaml`, and
the fix's pull request commits that file with the lockfile. A package
the fix pulls in that is as young still fails the pull request's install
until its exception is added by hand. An alert on `vitest`,
`@vitest/browser-playwright`, or the `vite` alias gets no pull request,
since Vite+ sets those: tick `vite-plus` on the Dashboard. A tick on an
npm release younger than 7 days opens a pull request pnpm refuses until
its versions are added to the project's `minimumReleaseAgeExclude` by
hand, under a comment giving the day they turn 7 days old, and dropped
then. An ordinary release waits 7 days. In a group, a release
still in its wait is left out of the pull request, is not listed on the
Dashboard, and joins on its group's first Sunday after its wait. An
image or a tool still in its wait has a branch of its own, listed under
Pending Status Checks: a tick takes it now. At most 20 of Renovate's
pull requests are open at once; a security fix ignores that limit.

A tick on the Dashboard takes what is listed under:

- Pending Approval: opens that pull request. Its heading says why it
  waits, and the pull request says how to finish it where Renovate
  cannot.
- Pending Status Checks: a branch whose every update is still in its
  wait, e.g. an image or a tool; the tick takes it now. An npm
  package's pull request installs only once its versions are added to
  the project's `minimumReleaseAgeExclude` by hand, as above.
- Group Size Not Met: Go's or Playwright's pull request until every part
  of the release can move (below). Leave it: it opens whole by itself, and
  a tick there opens only the parts that can, which fails lint.
- Awaiting Schedule: an ordinary update outside its Sunday window; the
  tick opens it now.
- Rate-Limited: a pull request held back while 20 are open; the tick,
  or "Create all rate-limited PRs at once", opens it within minutes.
- Open: rebuilds that pull request on the latest `dev`. Never use
  GitHub's "Update branch" on a Renovate pull request: it adds a commit
  that is not Renovate's, and Renovate then stops updating the branch.

Tick each update on its own, never "Create all pending approval PRs at
once": it opens every held update and major together, and closing one
refuses it until a newer version.

Merge a group first, then tick a held update or a major that rewrites
the same lockfile, so it is built on the merged group. After a security
fix is merged, tick its lockfile's group under Open, so the group is
rebuilt on top of it.

Go moves as three: the `golang` image of `docker/Dockerfile` and of
`measure/Dockerfile`, and `backend/go.mod`'s `go` line, in one pull
request, with no wait. A patch release is a critical or security fix by
Go's release policy, so its pull request opens with the first daily run
after Docker's image of it exists; until then the Dashboard lists it
under Group Size Not Met. A Go 1.N waits under Pending Approval: tick it
once its release notes and golangci-lint allow. If a newer patch lands
while one is open, the pull request can carry its line a day before its
image: lint is red until the next day's run.

Playwright moves as three: `playwright` and `@playwright/test` in
`web/pnpm-workspace.yaml`, and the image in
`scripts/compose.playwright.yaml`. The image has no wait, so the pull
request opens on the first Sunday after the two packages have had their 7
days; until then the Dashboard lists it under Group Size Not Met. If a
newer release lands while one is open, the image moves first, and lint is
red until the packages may follow. This pull request and `npm packages`
both rewrite `web/pnpm-lock.yaml`: after merging one, tick the other under
Open, so it is rebuilt on top. A security fix for one of the two packages
does not wait for the rest: it opens alone, and lint is red until the
other package and the image are moved on its branch by hand, as lint's
message says. An image built again under the same version waits under
Pending Approval.

A red pull request is a notice to finish it: push the fix onto its
branch. Renovate then leaves that branch alone and lists it as edited,
where a tick starts it over. If the fix finishes an issue, link the
issue under Development in the pull request's sidebar, since Renovate
writes the description. Also recheck the comments that name a version
of a library the pull request moves.
Closing a pull request refuses what it
proposes: Renovate does not open it again until a newer version, and the
Dashboard keeps it under a tick. A group that moves libraries to more
than one version, e.g. the week's npm packages, is the exception: it
comes back on its next run. To keep one library out of a group, merge a
rule like this into `.github/renovate.jsonc`'s `packageRules`, and the
group's pull request is rebuilt without it
([allowedVersions](https://docs.renovatebot.com/configuration-options/#allowedversions)):

```jsonc
// <why>, <link>. Remove when <version> is out.
{ "matchPackageNames": ["some-lib"], "allowedVersions": "<4.2.0" }
```

Or fix the code on the group's branch, as above.

"Repository Problems" at the top of the Dashboard names a dependency
Renovate could not look up; its run stays green. The run logs at info
level, since at debug Renovate prints the Dependabot alerts into the
public log; for a debug log, open the run, choose "Re-run
jobs", and tick "Enable debug logging".

An image's newer versions are found among its tags of the pinned tag's
shape, e.g. `18.6-trixie`, so an image that stops publishing that shape,
as when Debian moves on from trixie or Playwright from Ubuntu's noble,
gets no update. At each Debian or Ubuntu release, check the images' tags
by hand.

`make renovate` prints what Renovate would propose for a checkout and
writes its full report to a file it names, nothing else; run it after
changing `.github/renovate.jsonc`. The `Makefile` says what it reads,
including the token GitHub's lookups of the actions need.

## Local services

PostgreSQL, Mailpit, Meilisearch, and a Google emulator run in
Docker Compose (`docker/compose.dev.yaml`). From the repository root,
start them in the background:

```sh
make services-start  # creates .env from .env.example when it is missing
```

It returns once PostgreSQL accepts connections on `127.0.0.1:5432`
(`AMPLOP_POSTGRES_PORT` in `.env`) and the others are ready. It builds
the emulator's image the first time, which downloads emulate from
npm, and again after `google-emulator/` changes. PostgreSQL's and
Meilisearch's data live in Docker volumes and survive
`make services-stop`. To delete them and start empty, e.g. after
changing the user or password in `.env`, run `make services-wipe`. A
`.env` from before Meilisearch lacks `AMPLOP_MEILISEARCH_KEY` and
`AMPLOP_MEILISEARCH_URL`: Compose then stops with an error naming the key,
and `amplop start` with one naming the URL. Copy both lines from
`.env.example`.

For another Compose command on the running stack, name its project, e.g.
`docker compose -p amplop-dev logs mailpit`, or your
`COMPOSE_PROJECT_NAME` if you set one. Any other, e.g. `config`, needs the
whole command the `Makefile` builds: with `-f` alone, Compose reads
`docker/.env`, that of an [amplop run from this
checkout](backend/README.md#run-this-checkouts-image), and not your `.env`.
`make -n services-stop` prints the command without running it. Copy it
from `docker compose` on: what stands before that puts every setting of
the file into your shell, where the next Make command would use them,
also for another stack.

Message content is not in Docker: `amplop start` keeps it in the
checkout, in `.content/default`, or `.content/<name>` for a stack with its
own `COMPOSE_PROJECT_NAME` ([Message content
folder](backend/README.md#message-content-folder)). Make sets that path;
to use another, set `AMPLOP_CONTENT_FOLDER` in `.env`.
`make services-wipe` leaves these files, which may hold real mail: delete
them too, e.g. with `rm -rf .content/default`. Otherwise the daily
[sweep](backend/README.md#scheduled-cleanup) of a running server deletes
each one once it is old enough.

Mailpit catches mail sent to `127.0.0.1:1025` (`AMPLOP_MAILPIT_SMTP_PORT`)
and shows it at `http://localhost:8025` (`AMPLOP_MAILPIT_WEB_PORT`). It
deletes its messages when it stops. It keeps the newest 500. To send
amplop's mail there, save these settings on the web app's Settings page,
as an administrator:

| Field | Value |
|---|---|
| Server | `127.0.0.1` |
| Port | `1025`, or `AMPLOP_MAILPIT_SMTP_PORT` from `.env` |
| Security | None |
| Username and password | empty |
| From address and name | any, e.g. `amplop@example.com` and `amplop` |

Then send a test message and read it in Mailpit's web page. Every
message amplop sends arrives there too, e.g. verification links.

The Google emulator stands in for Google's sign-in and Gmail at
`http://127.0.0.1:4000` (`AMPLOP_GOOGLE_EMULATOR_PORT`), so connecting a
Gmail account works without a Google project. Its seeded mailboxes and
what it lacks are in [Google emulator](backend/README.md#google-emulator).
A `.env` made before it existed lacks the `AMPLOP_GOOGLE_*` lines; copy
them from `.env.example`.

To try real Gmail instead, create a Google client as
[Connecting Gmail](docker/README.md#connecting-gmail) says, with
`http://localhost:5173/api/v0/connected-accounts/google/callback` as its
redirect URI; Google allows plain http on localhost. Use a client of its
own, never a deployment's, as
[What Google limits](docker/README.md#what-google-limits) explains.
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
worker running, `go -C backend run ./cmd/amplop rebuild-search` rebuilds
it, and the worker does so itself every night ([Search
index](backend/README.md#search-index)). If `meilisearch` does not start,
e.g. after you switch commits, it may refuse the data in its volume:
`make services-wipe-search` deletes only the index, and the `Makefile`
says when it is needed; then run `make services-start` and rebuild.

A default stack from before the development Compose file had a `name` is
named after the checkout's folder, in lower case, and holds the same
ports. Remove it with its data: `docker compose -p <name> down -v`. If
that name is `amplop`, do this before you first start
`docker/compose.yaml` on the machine under the same name, its name today:
it would use the old stack's volumes. After that the name is the
deployment's, and the command, or `make services-wipe` from a commit
before the `name`, deletes its database.

A stack whose database was made before the development Compose file set
the locale is refused by `make db-migrate`, which says so: `make services-wipe
services-start`, with its `ENV_FILE` if it has one, makes it again with an
empty database.

### Gmail fixtures

Tests read Gmail's answers from fixtures in
`backend/internal/mail/provider/google/testdata`; those in `recorded`
are real answers. Record them only from a Gmail account made for
testing, never a personal mailbox, on a trial stack with that account
connected, and fetch only the messages made for the purpose:

1. Write the message as raw MIME and put it into that account with
   Gmail's `messages.insert`, which the connected account's permission
   allows. It arrives as received mail without being sent anywhere.
2. Fetch it with `messages.get` in `format=full`, and any part it sends by
   `attachmentId` with `messages.attachments.get`.
3. Replace the message and thread IDs, the account's address, the Google
   Cloud project number in the `Received` field, and every
   `attachmentId`, and save the answer under `recorded`.
4. Add a case to `receivedpart_test.go` saying what the answer shows.

The comments in `receivedpart.go`, beside that test, say what the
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
