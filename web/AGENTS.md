# AGENTS.md for `web/`

How web code and its tests are written. `../AGENTS.md` holds what
crosses the server and the web app, e.g. the API contract and the rules
for docs and comments. Before changing a screen, a component, or
interface text, read `DESIGN.md`; `README.md` says how to run, build,
and check.

A rule that lint or a test holds is not written here: run `make lint`,
do what its message says, and read the comment beside the setting in
`config/lint.ts` for the reason. Two messages need more than they say:

- "JSX nesting depth ... exceeds the configured maximum of 0", in a
  route file: a route file draws nothing. Move the markup into a page in
  its feature and hand it what the route read as props. A new layout
  route joins `layoutRoutes` in `config/lint.ts`.
- "Imported module should be assigned": an import made only for what a
  module does as it loads is a decision, and joins that rule's `allow`
  list in `config/lint.ts` with its reason.

## Files and names

- Before upgrading `vite-plus` or adding a Vite plugin, read the NOTE
  comments in `pnpm-workspace.yaml`.

## Reading and writing data

- `useQuery` is for GET operations, through the operation's generated
  hook, e.g. `useGetHealth()`, or its generated query options.
- A mail action, e.g. Archive, writes through mail's TanStack DB
  collection with `runAction`, not through its mutation hook, so every
  list shows the change at once and a refusal puts it back. An action
  the member presses goes through `perform`.
- A page never handles a 401 itself: `transport` tells the one
  session-end rule (`watchSessionEnd`, `README.md` "Routes"). A read's
  401 is left out of what the page shows; a write the member pressed
  says why it failed, as any failure does.
- `ApiError.status` is the actual HTTP status. Its optional `problem` is
  received data; use `status` for request decisions and preserve missing
  problems as missing.

## Components and styling

- `src/components/ui` is our code: edit a component to pass lint. Add
  one with `make web-add-ui NAME=dialog`.

## Tests

`README.md` "Checks and tests" says how to run tests and how to use the
fake server, the fake clock and the test routers.

### Which harness a test uses

- No test declares an app route again: its id, path, guard, or loader.
  A page's test opens the page through `appRouter`, the app's own
  router, and fakes only the server, with `fakeServer`.
- A component's test renders the component alone, inside `stubRouter`
  when it needs a router around it. Only a test of the router's own
  machinery makes up routes, e.g.
  `src/components/route-states.browser.test.tsx`.

### Time

- A test never sleeps or waits out one of the app's timers in real time:
  a poll, a delay, a press guard, a timeout. It fakes the clock with
  `fakeClock()` and moves it. Only the transport's unit tests call
  `vi.useFakeTimers` themselves, and one browser test that fakes only
  the date, with its reason beside the call.
- A wait that proves nothing happened moves the clock past where it
  would have happened, then checks with a plain `expect`. It never
  sleeps: a sleep as long as the app's own window comes up short on a
  busy machine.
- No test sleeps through an alert dialog's press guard or clicks its
  confirming button: it presses it with `pressInDialog`. Only the
  guard's own tests click it.
- A CSS transition or animation is real time too. A test waits for its
  end by what React Aria marks, e.g. nothing `data-entering` before a
  size is read, and a position that moves is read inside a retried
  assertion. Escape closes an open tooltip first, and the pointer rests
  where the last click was, so a test that closes a drawer or dialog it
  opened by a click presses its button, or moves the pointer away first.

### Setup and cleanup

- Cleanup is central: `src/test/setup.ts`, `src/test/browser-setup.ts`,
  and the test settings in `vite.config.ts`. A test file adds none, and
  its own `afterEach` holds only what no other file needs, e.g. a class
  it put on `<html>` or its own module's state. `README.md` "Setup and
  cleanup" names the three files that put a real global or method back
  themselves.
- A test makes its stubs and spies in the test or a `beforeEach`: one
  made once for the whole file is undone before its first test.

### What a test asserts

A test checks what a member sees or what the server got, so it still
passes after a change no member could notice.

- A test finds an element the way a member would: by role and name, by
  label, or by text. A CSS selector is only for something none of these
  finds, e.g. a scroll container or an element inside a message's frame.
- A test asserts what the screen shows. It reads the query cache, a
  collection, a hook's result, a class, or a library's `data-*` state
  only where nothing visible says the same fact, e.g. the theme's `dark`
  class on the page.
- A request count is asserted only where the request is the outcome: a
  write the server must get once, an `Idempotency-Key`, a read that must
  not repeat. The test names the doc rule it protects when there is one.
- An exact pixel value names the `DESIGN.md` rule it comes from, in a
  comment above it, e.g. `// DESIGN.md "Panes and widths": the sidebar
  is 240 px, its rail 56 px.` A number with no such rule becomes a
  relation: inside, left of, not wider than, as far above the Undo bar
  as above the window's edge.
- A test's name says the behaviour, not the mechanism: "shows the focus
  ring after the keyboard, not after a click", not "sets
  data-focus-visible".

### Where tests live

- A test sits next to the code it tests. A page's test sits in its
  feature's folder, e.g. `src/features/identity/members/page.browser.test.tsx`,
  or `src/features/identity/password-reset/pages.browser.test.tsx` for a
  feature's several pages.
- A test of the whole app sits in `src`, and the test kit's own tests in
  `src/test`.
- Helpers that only one feature's tests use sit in that feature's `test`
  folder, e.g. `src/features/identity/totp/test/helpers.ts`.

## Comments and lint exceptions

- In `web/`, a doc comment is Markdown prose in a block, `/**` and
  `*/` on lines of their own even for one line, the form of the
  "Comments and documentation" section of
  https://google.github.io/styleguide/tsguide.html without its tags:
  the types say what a tag would, so none, `{@link}` included.
- Text Markdown would read as markup, e.g. `<body>`, a glob, or a line
  that starts with `@`, goes in backticks; a declaration's name stays
  plain.
- A comment about several declarations stays `//`, with a blank line
  between it and the first, so no hover shows it for that one alone.
- A comment names the declaration it means, not the file it is in; a
  path is fine where what is meant is no declaration of this code, e.g.
  a doc, a stylesheet, a config, a test or setup file, a folder, a
  script, or backend code.
- A doc gives a declaration by its name. It adds the file's path where
  the name alone does not find it: what is meant is a file and no
  declaration, e.g. a config, a stylesheet, a test file or a folder. A
  path is written whole from the doc's own folder, never as a bare file
  name, and never with a line number.
- A lint exception gives its reason on the same line, after `--`:

  ```ts
  // oxlint-disable-next-line no-await-in-loop -- one page at a time.
  ```
