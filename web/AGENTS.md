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
