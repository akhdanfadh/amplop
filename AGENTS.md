# AGENTS.md

amplop is a Go API (`backend/`) and a React single-page app (`web/`). The
contract between them is `api/generated/openapi.json`. Read the doc for
the area you change before editing it:

- Go code: `backend/README.md`, especially Package layout and Adding a
  feature.
- Web code: `web/README.md`.
- A screen, component, or interface text: `web/DESIGN.md`.
- Setup, Make commands, an API change, or an issue or pull request:
  `CONTRIBUTING.md`.
- The public site (landing page and demo): `site/README.md`.
- The icon, the logo, and their copies: `brand/README.md`.

Then read the `README.md` of the folder you change and of each folder
above it, up to `backend/` or `web/`, where one exists: it says how that
folder's parts fit together. No tool loads a README by itself.

## Done

- `make lint` passes. It takes seconds, so run it after each change;
  `make check` runs it before the tests.
- `make check` passes. It needs Docker for the Go database and Google
  emulator tests; the emulator's first build also needs the npm registry.
  The web's browser tests need Playwright's Chromium, installed once as
  `web/README.md`, "Checks and tests", says.
- Generated code is committed with the change that caused it.

## Running things

- Trial runs use their own stack: copy `.env.example` to a file outside
  the repo, set other ports and a `COMPOSE_PROJECT_NAME`, and pass it as
  `ENV_FILE`, e.g. `make services-start dev ENV_FILE=/tmp/trial.env`. The
  default `.env` stack holds the developer's own data.

## Go

- Errors flow outward: feature handlers map known errors with
  `httpapi.NewProblem`, choosing status, type, and safe text. An
  explicitly mapped 5xx keeps that text. Unexpected errors are returned as
  is and become a logged, fixed 500; one caused by the request's own
  deadline becomes a 503 `service-busy` with `Retry-After`, and the
  cancellation of a request whose client left is logged at info as 499, in
  one place for every operation. Public error text and input messages
  contain no rejected values or causes.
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
  the text itself. The settings' secrets are held so: `server`,
  `cmd/amplop` and `identity.New` (the setup token) reveal each where
  they hand it to the code that uses it.
- An area's `New` (`internal/identity`, `internal/mail`) takes each
  dependency as an argument of a type of its own, so a swap does not
  compile; a dependency that would repeat a type gets a named type of
  its own first.
- No `var _ Interface = (*Type)(nil)` checks: each area's `New`
  (`internal/identity`, `internal/mail`) passes each implementation to
  the constructor that takes the interface, so the build already fails
  where one stops fitting.
- A write that spans features is one `Storage` method shaped as an
  update function, run in one transaction in the area's database
  package (`identitystore`, `mailstore`). Feature code receives no
  transaction, transaction provider, or transaction in
  `context.Context`.
- A transaction that writes runs at READ COMMITTED and takes its locks in
  the order the package comment of `internal/infra/postgres` gives, never
  going back up; a lock that fits no rank is added to that list first.
- Names: middleware `with<Thing>`, an area's registration `Register`,
  feature registration `register<Feature>`, operation registration
  `register<Operation>`, handlers `handle<Operation>`. An operation is
  registered on its access level's group, e.g. `api.Member()`; identity's
  handlers read the checked session with `currentFrom`, mail's read the
  caller with `httpapi.CallerFrom`.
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
- Every operation lists one tag its area's `Register` adds, or one of the
  kit's two (`infra/httpapi/tags.go`), and a summary that is a Title Case
  title of at most five words, e.g. "Sign In with Code"; what it does in
  detail goes in `Description`.
- A signed-in operation answers 401 only when no session is left: the
  web reads every 401 on a signed-in page as an ended session
  (`watchSessionEnd`). A wrong password or code there is a 403 or 422.
- A 204 response needs transport work first: `web/src/api/transport.ts`
  requires a response schema.
- The server links only these web addresses, in emails and redirects:
  `/sign-in`, `/verify-email`, `/reset-password`, `/register/complete`,
  `/security`, and `/connected-accounts`. The web keeps each a page, or a
  redirect to one, wherever its pages move; a new one joins the list in
  `web/src/entry-paths.browser.test.tsx`.

## Web

- Writes go through generated mutation hooks, e.g.
  `useCreateLabel()`; `useQuery` is for GET operations. Mail
  actions are the exception: `runAction` (`web/src/features/mail/conversations/actions.ts`)
  writes through the mail's TanStack DB collection, so every list shows
  the change at once and a refusal puts it back.
- A page never handles a 401 itself: `transport` tells the one
  session-end rule (`watchSessionEnd`, web/README.md "Routes"). A read's
  401 is left out of what the page shows; a write the member pressed
  says why it failed, as any failure does.
- `ApiError.status` is the actual HTTP status. Its optional `problem` is
  received data; use `status` for request decisions and preserve missing
  problems as missing.
- No test declares an app route again (its id, path, guard, or loader).
  A page's test opens it through `appRouter`
  (`web/src/test/app-router.ts`), the app's own router, and fakes only the
  server, with `fakeServer` (`web/src/test/server.ts`); a component's test
  renders the component alone; only a test of the router's own machinery
  (`route-states`, the setup gate, the root) makes up routes.
  web/README.md "Checks and tests" has the rest.
- `src/components/ui` is our code: edit a component to pass lint. Add
  one with `make web-add-ui NAME=dialog`.
- Before upgrading `vite-plus` or adding a Vite plugin, read the NOTE
  comments in `web/pnpm-workspace.yaml`.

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
- `README.md` says what amplop is and does, how to run it, what it cannot
  do, and where the docs are. It may name the technologies and standards a
  design decision chose, and keeps the quick start's commands and steps,
  which a self-hoster needs first.
- A doc that changes with the code changes in the same commit.

## Comments

- A doc comment says what the code does, its inputs, and what it returns.
  A reason sits inline above the line it explains. A reason that belongs
  to no single line is a `DESIGN:` paragraph after the doc sentence.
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
- In `web/`, a doc comment is Markdown prose in a block, `/**` and
  `*/` on lines of their own even for one line, the form of the
  "Comments and documentation" section of
  https://google.github.io/styleguide/tsguide.html without its tags:
  the types say what a tag would, so none, `{@link}` included. Text
  Markdown would read as markup, e.g. `<body>`, a glob, or a line that
  starts with `@`, goes in backticks; a declaration's name stays plain.
  A comment about several declarations stays `//`, with a blank line
  between it and the first, so no hover shows it for that one alone. A
  comment names the declaration it means, not the file it is in; a path
  is fine where what is meant is no declaration of this code, e.g. a
  doc, a stylesheet, a config, a test or setup file, a folder, a
  script, or backend code.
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
