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

Development happens on `dev`, and pull requests target it.
`main` holds what was last sent for release: only a release's pull request goes there ([Cutting a release](#cutting-a-release)), and a fix is made in `dev` first.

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
half of it, each without its linters. `make test-backend-race` runs the Go
tests under Go's race detector, which reports two goroutines touching the
same memory; `make check` leaves it out because the detector makes the
tests much slower, and [Checks on GitHub](#checks-on-github) says which
runs there have it. `make check-scripts` tests the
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
`backend/`, that GitHub's `checks-passed` fails for each job that did not
pass, when the web tests' browser image is pulled, that a
shard of the web tests runs alone, which Dockerfile and name `make image`
builds with, what `make push-image` refuses and prints, that it and
`make check-image` clean up after themselves or say what they could not
remove, what stops a release and in which order one is published and
named, that each `make services-` target acts only on the stack its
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
mail or restore in Chromium, failing on anything the browser blocks.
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
for the machine's own type, which must log its version. Then it names the
image there as a release does, and makes a release's files. `make check`
leaves these five out, from `make check-app` on, since they build images
and take minutes.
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
that a release waits for its approval and for every job before it,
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
`check-backend`, `test-backend-race`, `check-web`, `check-app`,
`check-upgrade`, `check-upgrade-file`, `check-oldest-file`, and
`check-image`. `test-backend-race`, the Go tests under Go's race
detector, runs on a push to `dev`, in the weekly run, and on a pull
request into `main`; any other pull request skips it.
`check-web` is several jobs, each with a part of the web's test files,
e.g. `check-web (2/3)`. `make <job>` repeats a red job on a machine with
Docker; `make check-web WEB_SHARD=2/3` repeats that one alone, and without
`WEB_SHARD` it runs every web test. `lint` has one more step on a
pull request into `main` ([Cutting a release](#cutting-a-release)), and one
on any other pull request, which refuses one that brings `main` in. A new
push to a pull request cancels its older run. A last job, `checks-passed`,
passes only when every job before it passed, except a `test-backend-race`
skipped as above, so the ruleset of `dev` and `main` requires only that
one check, and a pull request without it cannot merge. A new job in
`.github/workflows/checks.yml` is added to its `needs`, which `make lint`
checks, never to the ruleset.

A pull request need not be on the latest `dev` to merge. Pull requests
are tested apart, so after a batch of merges, e.g. Monday's Renovate
pull requests, the run on `dev` tests them together, and is the first
to run the Go tests under the race detector. GitHub emails a red
run on `dev` to whoever merged. It blocks nothing by itself, but every
new pull request then starts from a red `dev`, and running it again does
not help. Fix it with GitHub's Revert button on the merged pull request
the red run names, which opens a new pull request that goes through the
checks, or with a fix. A data race is the exception: it shows only when
two goroutines happen to meet, so an earlier merge may have brought it,
and a green rerun does not clear it. Find the code in the race report
before you revert.

A workflow names each action by its tag, and
`.github/workflows/actions.lock`, written by `gh actions-lock`, pins it
to a commit. The repository's Actions settings refuse an action that is
not pinned, and run only GitHub's own actions and those on the
settings' allowed list, so a new action from anyone else is added there,
as `owner/name@*`, before its first run.

The goal is 15 minutes for the slowest job, on GitHub's standard
runner. A slower check is a bug to fix. Each job is stopped at 30
minutes, which catches a hang. If `check-backend` or
`test-backend-race` misses the goal, look first at the cost of hashing
passwords in tests, where most of the race detector's extra time is
expected to go. Running a package's tests in parallel (`t.Parallel`) is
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
4. Everything else they run: the build, lint, the built image in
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
finds; data races, on a pull request that is not into `main`, which the
run on `dev` looks for; Gmail beyond what the emulator plays, tried by
the owner at each release; meaning shared by server and web, look and feel, and
assistive tools, left to review and a trial stack; whether a test would
notice a break; a pull request that changes the checks themselves (the
workflows, the `Makefile`, and the scripts and settings they run), whose
run follows its own change: review holds it; and code in Renovate's own
packages, which runs with a token that can merge to `dev` unreviewed:
Renovate's waits, its lockfile, and its own pull request hold it.

Not yet true: the release run does not yet run the checks named above
([#34](https://github.com/akhdanfadh/amplop/issues/34)); and there is no
migration linter.

A red result means something is broken. Nothing retries by itself, at
any level: a retry would hide a test that fails by chance. A test that
fails with no cause in the code is a bug: it is fixed, or taken out of
the run with an issue, within 7 days. A run that is red because a
registry or GitHub was down is run again by hand from its page.

## Cutting a release

A merge into `main` starts the release run (`.github/workflows/release.yml`), and nothing else does.
It reads the version from `docker/compose.yaml`, builds the image, and waits.
Nothing is named or published before the repository's owner approves it on the run's page.

```mermaid
flowchart LR
  version[The version's pull request, into dev] --> branch[release/vX.Y.Z]
  branch --> main[Release vX.Y.Z, into main]
  main --> check[check-release]
  check --> build[build: the image with no name, the files, the summary]
  build --> approval{Approved?}
  approval -- yes --> publish[publish: the release, then vX.Y.Z, v0, and latest]
  approval -- no --> nothing[Nothing is published]
```

### Once, before the first release

Of these rows, the first job of a run checks only the environment: it fails when `release` does not exist, has no required reviewer, lets administrators bypass its rules, or takes runs of another branch than `main`.
It does not check who the reviewer is, "Prevent self-review", or the other rows.

| Where on GitHub | What |
|---|---|
| the branch `main` | Made from a commit of `dev` that has no `release.yml` yet, so that making it starts nothing. Then it joins `dev` in the targets of the repository's ruleset. |
| the environment `release` | Required reviewer: the owner. "Prevent self-review" off, "Allow administrators to bypass configured protection rules" off, and `main` as its only deployment branch. |
| the repository's settings | Immutable releases on. `gh api repos/akhdanfadh/amplop/immutable-releases` then says `"enabled":true`. |

The approval holds a mistake, not someone who may write to the repository: a branch's own `release.yml` can leave the environment out, and GitHub has no setting that ties a token's right to write to a branch.
Nor does it hold back an agent that works with the owner's account, which may approve.
The first run that pushes an image creates the package `amplop`.
It [takes the repository's visibility](https://docs.github.com/en/packages/managing-github-packages-using-github-actions-workflows/publishing-and-installing-a-package-with-github-actions#default-permissions-and-access-settings-for-packages-modified-through-workflows), so it is public before any approval.
Should it be private all the same, make it public before you approve: `publish` fails when it cannot pull the image without a login.
[A public package cannot become private again](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#configuring-visibility-of-packages-for-your-personal-account), and anyone can pull an image from it that waits or was rejected: the package's page lists its digest.

### Each release

1. One pull request into `dev` writes three things:
   - the version, in the two lines of `docker/compose.yaml` that name it, without a digest;
   - the note, `docker/release-notes/vX.Y.Z.md`: a summary of one or two sentences, then the sections "Before you upgrade", "Security", "New", and "Fixed".
     An empty section is left out, except the first, which then says "Nothing to do."
     The run adds each image that changed, and whether the database restarts because its service in `compose.yaml` changed.
     When only its network changed, write yourself that the database restarts;
   - in `backend/internal/infra/postgres/release.go`, `previousRelease`, the last published release, and `installFirst` when a database must not skip a release.
2. Reject a run that still waits for its approval.
   GitHub does not say whether it holds back the next one, and of two runs that wait behind another, the newer cancels the older ([Concurrency](https://docs.github.com/en/actions/concepts/workflows-and-actions/concurrency)).
   Once `main` has moved on, an older run that has not published is refused, also when it is approved.
3. Make the release's branch from that pull request's merge, here the newest commit of `dev`, and send it to `main`:

   ```sh
   git fetch --tags origin
   git switch -C release/v0.2.0 --no-track origin/dev
   git merge -s ours --no-edit origin/main
   git push -u origin release/v0.2.0
   gh pr create --base main --title "Release v0.2.0" --body ""
   ```

   `-s ours` keeps the branch's own files and only records that `main` is part of its past, so `main` becomes exactly the branch.
   To make the branch anew while its pull request is open, run the same commands, push with `--force-with-lease`, and leave out the last one.
4. Merge the pull request once its checks pass.
5. Read the run's page: the version, the commit, the image's digest, the note, and every pull request since the last release.
   The note names each one an operator should know of.
6. Approve or reject.
   Nothing is left to do after it.

`scripts/check-release-branch.sh` checks the branch, in `lint` on the pull request and again in the run's first job.
It cannot see what was changed in a copied commit, by a conflict or by hand: `git diff <last tag> HEAD` on the branch shows that.
If it is red, this repeats it:

```sh
git fetch --tags origin && git fetch origin pull/<number>/merge && git checkout --detach FETCH_HEAD && make check-release-branch
```

- A pull request opened into `dev` by mistake is red in `lint`: change its base to `main`, then close and reopen it, so that the checks run again.
- Nothing goes from `main` back into `dev`: not a release's branch, not `main` itself, and no branch cut from it.
  A release's branch took `main` in with none of its files, so the merge could delete a fix that shipped.
  `scripts/check-not-from-main.sh` refuses it on every pull request that is not opened into `main`; in a stack, on the part that brings it.
- A conflict on it means that `git merge -s ours origin/main` is missing.
  Do not press "Resolve conflicts".

### When not everything in `dev` ships

A release's branch never starts from `main`.
Only its start and what is copied onto it differ, and every change is in `dev` first:

| Case | The branch starts from | Then copied onto it |
|---|---|---|
| a normal release | `origin/dev`, at the version's merge | nothing |
| the run was rejected, and everything new in `dev` may ship too | `origin/dev`, after the fix | nothing |
| the run was rejected, nothing was released since, and only the fix joins what was tried | `origin/main^2`, the rejected branch | the fix |
| a fix ships alone | `v0.2.0^2`, the last release's branch | the fix, then its version's pull request |

When only the fix joins a rejected release, step 3 becomes:

```sh
git fetch --tags origin
git switch -C release/v0.2.0 --no-track 'origin/main^2'
git cherry-pick -x -m 1 <the fix's merge into dev>
git merge -s ours --no-edit origin/main
git push -u origin release/v0.2.0
gh pr create --base main --title "Release v0.2.0" --body ""
```

For a fix that ships alone, it becomes:

```sh
git fetch --tags origin
git switch -C release/v0.2.1 --no-track 'v0.2.0^2'
git cherry-pick -x -m 1 <the fix's merge into dev>
git cherry-pick -x -m 1 <the version's merge into dev>
git diff v0.2.0 HEAD
git merge -s ours --no-edit origin/main
git push -u origin release/v0.2.1
gh pr create --base main --title "Release v0.2.1" --body ""
```

- Read the diff: only the fix, the version, the note, and `previousRelease` may differ.
  `previousRelease` must name the last release.
  When `dev` named a version that was rejected, the copy lacks that line, and maybe a change of `installFirst`: write it by hand.
  Mend a line with `git commit --amend`, and keep the line `(cherry picked from commit ...)`.
- The version's copy conflicts when `dev` names a version that was rejected.
  For that commit alone, add `-X theirs`, which takes `dev`'s lines, and read the diff with more care.
- A part of a stack that was merged at once has no merge of its own: copy its commits with `git cherry-pick -x <first>^..<last>`.
- A fix with a migration ships alone only when `dev` has no unreleased migration before it.
  Else it leaves a gap in the numbers, which a Go test refuses: release from `dev`.
- Afterwards `dev` names the fix's version.
  Before a rejected release is sent again, from `dev`, write its version, its note, and `previousRelease` again.

### A run that stopped

Nothing retries by itself.
When `publish` failed, "Re-run failed jobs" on the run's page goes on with the same image; when `build` failed, it builds a new one.
Each step may run again.
GitHub allows that for 30 days; finish it before the next release.
After that:

- When the release is published, give the names by hand, signed in to `ghcr.io` and with the digest from the release's `compose.yaml`, e.g. `scripts/name-image.sh ghcr.io/akhdanfadh/amplop sha256:<digest> v0.2.0`.
  The exact name may be missing; `v0` and `latest` may still name the release before, and are given too unless a newer release is out.
- When it is not, send the same branch again, from `origin/main^2`, in a new pull request.

When something had to be fixed, a new pull request into `main` starts a new run.

### A bad release that is out

Never delete it: servers were installed from its files, and its number cannot be used again.

1. Take servers that upgrade by themselves off it: name the release before again, with the digest from its `compose.yaml`, and point the address of the latest files at it.
   The release directly before runs on the updated database ([Going back](docker/README.md#going-back)).

   ```sh
   scripts/name-image.sh ghcr.io/akhdanfadh/amplop sha256:<digest> v0
   scripts/name-image.sh ghcr.io/akhdanfadh/amplop sha256:<digest> latest
   gh release edit v0.1.0 --latest
   ```

2. Say in the bad release's note what is wrong.
   Its note can still be edited; its files and its tag cannot.
3. Ship the fix alone, under the next number.
   Repeat in its note what the bad release's note says on images, the restart, and "Before you upgrade": the run compares with the newest release, which is the bad one, and servers come from the one before.

Do not run the bad release's job again: it moves both names back to it.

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
