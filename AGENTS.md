# AGENTS.md

amplop is a Go API (`backend/`) and a React single-page app (`web/`). The
contract between them is `api/generated/openapi.json`. Read the doc for
the area you change before editing it:

- Go code: `backend/README.md`, especially Package layout and Adding a
  feature.
- Web code: `web/AGENTS.md`, the rules for writing web code and its
  tests, then `web/README.md`. If your tool did not load `web/AGENTS.md`
  by itself, read it before editing under `web/`.
- A screen, component, or interface text: `web/DESIGN.md`.
- Setup, Make commands, an API change, an issue or pull request, or a
  release: `CONTRIBUTING.md`.
- A measurement, or the seeding tool: `measure/README.md`.
- The public site (landing page and demo): `site/README.md`.
- The icon, the logo, and their copies: `brand/README.md`.

Then read the `README.md` of the folder you change and of each folder
above it, up to `backend/` or `web/`, where one exists: it says how that
folder's parts fit together. No tool loads a README by itself.

## Done

- `make lint` passes. It takes seconds, so run it after each change;
  `make check` runs it before the tests. It needs Docker running, for
  ShellCheck.
- `make check` passes. It needs Docker for the Go database and Google
  emulator tests; the emulator's first build also needs the npm registry.
  The web's browser tests need Playwright's Chromium, installed once on
  macOS and run by Docker on Linux, as `web/README.md`, "Checks and
  tests", says.
- Generated code is committed with the change that caused it.

## Running things

- Trial runs use their own stack: copy `.env.example` to a file outside
  the repo, set other ports and a `COMPOSE_PROJECT_NAME`, and pass it as
  `ENV_FILE`, e.g. `make services-start dev ENV_FILE=/tmp/trial.env`. The
  default `.env` stack holds the developer's own data.

## Go

- Errors flow outward: feature handlers map known errors with
  `httpapi.NewProblem`, or with `httpapi.NewFailure` for a 5xx, choosing
  status, type, and safe text. An explicitly mapped 5xx keeps that text.
  Unexpected errors are returned as is and become a logged, fixed 500;
  one caused by the request's own deadline becomes a 503 `service-busy`
  with `Retry-After`, and the cancellation of a request whose client
  left is logged at info as 499, in one place for every operation.
  Public error text and input messages contain no rejected values or
  causes.
- A throttle's refusal is an `*attemptlimit.Error` carrying its wait; map
  it with `httpapi.RetryAfter`, which adds `Retry-After`.
- An operation answers only the web app's `fetch()` calls, and one tagged
  Redirects only a page load, through `withFetchDest`. One a browser
  loads another way, e.g. a message body in a frame or an image, lists
  its `Sec-Fetch-Dest` values under `httpapi.FetchDestKey`. A GET changes
  nothing either way.
- Services take a `*slog.Logger` from their area's `New`
  (`internal/identity`, `internal/mail`), which `internal/server` hands
  the one logger `logging.New` built in `cmd/amplop`. Log with the
  request's context, e.g. `logger.WarnContext(ctx, ...)`, so the line
  carries its `request_id`.
- Hold a new secret (a password, a token, a key) as `sensitive.Text`
  (`internal/util/sensitive`), and call `Reveal` only where code takes
  the text itself. The settings' secrets are held so: `postgres` (the
  database password), `google` (the OAuth client secret), `meilisearch`
  (the search index's key), and `setup` (the setup token, at its one
  comparison) reveal each where they hand it to the code that uses it.
- An area's `New` (`internal/identity`, `internal/mail`) takes each
  dependency as an argument of a type of its own, so a swap does not
  compile; a dependency that would repeat a type gets a named type of
  its own first.
- A feature's `New` takes storage, other features' services, kit values, a
  connector, settings, the clock and the logger, in that order. An area's
  `Register` and each `register<Feature>` take the kit's target first,
  then services in the order the area's API package mounts them, with
  those only its jobs use after them, then a connector, settings, the
  clock and the logger.
- No `var _ Interface = (*Type)(nil)` checks: each area's `New`
  (`internal/identity`, `internal/mail`) passes each implementation to
  the constructor that takes the interface, so the build already fails
  where one stops fitting.
- A write that spans features is one `Storage` method shaped as an
  update function, run in one transaction in the area's database
  package (`identitystore`, `mailstore`). Feature code receives no
  transaction, transaction provider, or transaction in
  `context.Context`. The one exception is an area's steps after a restore
  (`postgres.RestoreSteps`), which the database kit hands the transaction
  that ends the restore.
- A transaction that writes runs at READ COMMITTED and takes its locks in
  the order the package comment of `internal/infra/postgres` gives, never
  going back up; a lock that fits no rank is added to that list first.
- Names: middleware `with<Thing>`, an area's registration `Register`,
  feature registration `register<Feature>`, operation registration
  `register<Operation>` and handlers `handle<Operation>` with the
  operation's ID, e.g. `registerCreateSession` and `handleCreateSession`
  for `createSession`. An operation is registered on its access level's
  group, e.g. `api.Member()`; identity's handlers read the checked session
  with `currentFrom`, mail's read the caller with `httpapi.CallerFrom`.
  One noun per concept across file, function, and test: `requestlog.go`,
  `withRequestLog`, `TestRequestLog`.
- One verb per kind of test: `Validate` holds input to a rule and returns
  an error; `Parse` does that and returns the normalized or typed value;
  `Verify` compares a secret with its stored form; `check` asks whether
  saved state is still usable at a time. `Match` finds which of several
  stored forms a secret matches.

## API contract

Rules live in the server, for every client (this web app, a phone app, an
agent). The server enforces every rule, and a refusal names its reason with
a stable problem type; a reason a client acts on differently, e.g. a second
409 on one operation, gets its own. A client decides what to offer only
from the API, the contract's limits and enums or a response such as
`allowedActions`, never from its own copy of a rule; its words may still
explain one. An item lists `allowedActions` only where the server refuses
some actions on some items, e.g. members (an administrator can't be
deactivated) and registration (`open` needs tested system email); which
allowed action fits the screen is the client's choice, e.g. mail's toolbar
from a conversation's flags.

The web app reads these from the contract; keep them stable:

- Not-blank text is `pattern:"\\S"`, which the web words as "Can't be
  blank.". Any other not-blank pattern reads "Enter a valid value.".
- An email address field is `format:"idn-email"`. The server words any
  failure of it as "Enter an email address, like name@example.com."
  (`invalidEmailMessage`), and the web's `emailAddress` check says the
  same; length limits keep their own text.
- Field limits (`minimum`, `maximum`, `minLength`, `maxLength`,
  `maxItems`) are the web's error messages, so changing one is a
  contract change.
- A 422's `errors[].location` is `body.<field>`, e.g.
  `body.items[3].tags`; only that marks the field in a form.
- amplop problems require `type`, `status`, `title`, and `detail`. Types use
  versioned URI references, e.g. `/api/v0/problems/validation-error`.
  `instance` is initially omitted. Tracing uses `X-Request-ID`.
- Give each problem type the web compares a response example, unless it
  is a shared one (`sharedProblems`), and type the web's constant with
  `ProblemType`, which lists only the shared types and those an example
  shows.
- A write a client may repeat by itself, e.g. one that takes an
  `Idempotency-Key`, sets `Extensions: httpapi.Idempotent()`; its doc
  comment (`infra/httpapi/idempotent.go`) says which writes qualify.
- A 503 `updating` means the request was not handled: a client may send any
  request again after it.
- The web reads the types `updating` and `stopping`, and asks
  `GET /api/v0/ready` until a 2xx, whatever its body, or amplop's own 404
  (the type `not-found`), which a release without that check answers, ends
  the wait.
- Every operation lists one tag its area's `Register` adds, or one of the
  kit's two (`infra/httpapi/tags.go`), and a summary that is a Title Case
  title of at most five words, e.g. "Sign In with Code"; what it does in
  detail goes in `Description`.
- A signed-in operation that lets someone in who could not get in before,
  or takes away someone else's access, e.g. a save of the system email
  settings or a member's deactivation, takes the account's password as
  `currentPassword` in the same request:
  `backend/internal/identity/README.md`, "Decisions across features".
- A signed-in operation answers 401 only when no session is left, always
  with the type `unauthenticated`: the web reads that type as no session
  (`isSessionEnded`), which ends an open signed-in page
  (`watchSessionEnd`), and any other 401 as an ordinary failure. A wrong
  password or code there is a 403 or 422.
- A 403 of the type `session-on-hold` means that maintenance keeps the
  account out: the request was not handled and the session stays. A client
  may send any request again once `GET /api/v0/maintenance` says that
  maintenance has ended. `under-maintenance` is a form's own refusal: show
  it, never wait on it.
- The server links only these web addresses, in emails and redirects:
  `/`, `/sign-in` (with `prompt=login`, which opens the form also over a
  session), `/verify-email`, `/reset-password`, `/register/complete`,
  `/security` (in messages already sent), and `/connected-accounts`. The
  web keeps each a page, or a redirect to one, wherever its pages move; a
  new one joins the list in `web/src/entry-paths.browser.test.tsx`.

## Docs

- The code is the source of truth, and a fact is written once. What code
  does and why, and what one component draws, sits in the comment beside
  it. What every screen shares, and a behaviour or rule that crosses many
  files, sits in the doc. The other side links and does not repeat, and
  neither does a second doc.
- A doc says about one screen only what no comment, test title or API
  description already states: how several files together give one
  behaviour, naming each, and a decision across files with its reason,
  or a choice rejected or left for later. What one component draws or
  does is said once, in its comment, and each behaviour a member sees is
  named by a test's title. Before a sentence stays, search the comments
  and test titles for it; one that holds it takes its place.
- A doc says what is. A description of something not built yet lives in
  the issue that asks for it.
- A rule a tool holds, e.g. a lint setting or a test, stays with it: its
  message says what to do instead, and a comment beside it says why. No
  doc restates it.
- A README sits beside what it describes: one per area, one in a
  feature's rules package when there is more than one sentence to say,
  and one in `mail/provider`. It says how parts fit and why, and holds no
  number or limit the code holds. A number in a contract description is
  built from its constant. The one exception is the table of limits in
  `docker/README.md`: a `TestDeployGuide` beside each limit's constant holds
  its numbers.
- `README.md` says what amplop is and does, how to run it, what it cannot
  do, and where the docs are. It may name the technologies and standards a
  design decision chose, and, once a release exists, the quick start's
  commands and steps, which a self-hoster needs first.
- A doc that changes with the code changes in the same commit.

## Comments

- A doc comment says what the code does, its inputs, and what it returns.
  A reason sits inline above the line it explains. A reason that belongs
  to no single line is a `DESIGN:` paragraph after the doc sentence. A
  feature's or area's package comment is one sentence, and its
  package-wide reasons go to its README; every other package keeps a
  `DESIGN:` paragraph where it has one.
- A doc comment, including one on a field or a test, writes another
  declaration's name as a doc link, e.g. `[account.ErrUserNotFound]` or
  `[Outgoing.To]`, when `go doc` can resolve it: an exported name in the
  same package, in a package that package imports, or in a one-word
  standard library package such as `errors`. Never write a full import
  path, e.g. `[amplop/internal/identity/account.ErrUserNotFound]`; gopls
  cannot jump to it, so write the name plainly. The comment on an
  unexported declaration or a test may also bracket an unexported name
  in its package, e.g. `[emailQueue]`; `go doc` shows it as text, but
  gopls jumps to it. The comment on any other exported declaration
  writes such a name plainly. See
  https://tip.golang.org/doc/comment#links.
- In `web/`, the form of a doc comment and of a lint exception is in
  `web/AGENTS.md`, "Comments and lint exceptions".
- A check that holds input to a rule names the rule's source above it,
  unless the code already says it: an RFC, a library's behaviour, an
  attack, or amplop's own choice, e.g. `// SASL PLAIN guarantees only 255
  octets (RFC 4616).` A reader can then tell a protocol limit from a
  number someone picked. A comment that restates the check adds nothing.
- `NOTE:` marks only a surprise a reader must know: a tool's unexpected
  behaviour, a workaround, a dependency on undocumented behaviour.
- When the order of steps matters for a reason the code cannot show (a
  lock held, a row written first, a refusal before a costly step), number
  those steps and give the reason: `// 2. Lock the system email settings.
  <reason>`. Do not number steps whose order is obvious. An interface
  method's doc comment states the order instead, as the contract an
  implementation must meet.
