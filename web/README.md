# amplop web app

The browser app: React with TanStack Start, served as a single-page application, calling the Go server through a generated client.
Running `make` in the repository root lists a shortcut for most commands here.

## Run the app

The browser app in `web` requires pnpm.
`package.json` pins the pnpm and Node.js versions: another installed pnpm downloads and runs the pinned one, and `pnpm install` downloads the pinned Node.js, which the `pnpm` scripts then use.
From `web`, install dependencies and start the development server:

```sh
pnpm install
pnpm dev
```

Then open `http://localhost:5173`.
The app is a single-page application (SPA): the server sends the same HTML page for every path, and the browser renders the matching route.
There is no server-side rendering.

The development server forwards every `/api` request to the Go server, so the browser talks to one address.
Start the Go server as well; while it is down, `/api` requests get a plain-text 502, not Problem Details.

| Variable              | Default                 | Meaning                                                                                                    |
| --------------------- | ----------------------- | ---------------------------------------------------------------------------------------------------------- |
| `AMPLOP_PROXY_TARGET` | `http://127.0.0.1:8080` | Go server URL that `/api` requests go to. Change it with `AMPLOP_HTTP_ADDR`, e.g. `http://127.0.0.1:9090`. |

## Production build

Build and serve the production files locally:

```sh
pnpm build
pnpm preview
```

The build writes the browser files to `dist/client`, where `_shell.html` is the page for every path.
The rest of `dist` is only used by the build and `pnpm preview`, which forwards `/api` the same way.

A deployed server does not use `pnpm preview`: the Go binary embeds `dist/client` and serves it.
From the repository root, `make backend-build` builds both; [The web app](../backend/README.md#the-web-app) describes how Go answers each path.
Go caches every file under `assets/` for a year, so only the build's hashed files may go there; a `public/assets` folder would be cached the same way and its changes not seen.

### Content-Security-Policy

Go sends the built app with a Content-Security-Policy; its value is in [Security headers](../backend/README.md#security-headers).
The development server sends none, so `make check-app` ("Checks on GitHub" in [CONTRIBUTING.md](../CONTRIBUTING.md#checks-on-github)) is the one check that runs the built app under the policy.
Its walk (`e2e/app.spec.ts`) visits every page but those that need mail or a restore, and fails on anything blocked on them; after a change to a conversation, the outbox, or compose with an account, check its console in the built app by hand.
`AGENTS.md` "Under the Content-Security-Policy" says what the policy lets through.

## Vite+

The app uses [Vite+](https://viteplus.dev), whose `vp` command runs Vite.
It is installed with the other dependencies, so the `pnpm` scripts need no global install.
Vite+ replaces the `vite` package with its own copy and includes Vitest; `pnpm-workspace.yaml` pins all three, with Vitest's Playwright browser provider, `@vitest/browser-playwright`, and the four must change together.
To upgrade, change the `vite-plus` version there, then follow what `make lint` prints.

## Source layout

Code for one feature stays together, with its form schemas and tests, and shared code sits in the folder for its job.
A feature's folder sits in one of the server's two areas ([Package layout](../backend/README.md#package-layout)), so a new feature is a new folder in its area.
Lint holds what may import what, and its settings say why (`config/lint.ts`).

```text
src/
  api/          the generated client, the transport, errors, retries, the session, amplop's updates
  app/          what is drawn round every page: the shell, the signed-in frame, the settings sidebar
  components/   shared components; ui/ holds the shadcn components, form/ the form kit
  features/
    identity/   accounts, sign-in, two-factor, registration, maintenance, system email
    mail/       connected accounts and the mail in them
  hooks/        React hooks no one feature owns
  lib/          what any folder may import, and draws nothing, e.g. dates, the theme, where focus goes by itself
  routes/       one file per route: its address, guard, loader and tab title
  test/         the test kit: the fake server, the fake clock, the two routers
  router.tsx    the app's router and what every page gets from it
  styles.css    the tokens and base styles
```

How an area's features fit together is in its README: `src/features/identity/README.md` and `src/features/mail/README.md`, with `src/features/mail/conversations/README.md` for mail's largest folder.

What this layout costs:

- `src/features/mail/conversations` stays the largest folder by far, one flat list: its parts import each other too much to come apart.
- What puts the two areas together lives outside them, in a route or `src/app`: the mail frame is written in its route, and the settings sidebar, which names pages of both areas, in `src/app`.
- A route and its page are two files, so a change to what a page takes from its route edits both.

## Following a feature

Two walks through the code, by file and name.

### A settings form: saving System email

1. **The address.** `/settings/system-email` is `src/routes/_app/settings/_admin/system-email.tsx`.
   Two layout routes guard it first: `src/routes/_app.tsx` reads the session with `readSession`, or `heldSession` once the app is open, and `src/routes/_app/settings/_admin.tsx` throws `notFound()` for a member.
2. **The data.** In the route file, `systemEmailLoader` is `cachedLoader` over `getGetSystemEmailQueryOptions`, so the page draws with the settings read.
   The route hands the answer to the page as `loaded`.
3. **The page.** `SystemEmailPage`, in `src/features/identity/system-email/page.tsx`, reads the same query with `useGetSystemEmail`, so a later save shows in place.
4. **The form.** `SettingsForm`, in `src/features/identity/system-email/settings-form.tsx`, is built with `useAppForm`.
   `settingsSchema`, in `src/features/identity/system-email/settings-schema.ts`, adds the rules between fields, and `request.options` runs it.
   A submit that passes sends nothing yet: it opens `PasswordDialog`, in `src/features/identity/password-proof/dialog.tsx`, or closes the form where nothing changed.
5. **The write.** `useSaveSystemEmail` is the generated mutation hook.
   `PasswordForm`, in `src/features/identity/password-proof/form.tsx`, is the dialog's form and sends it with the password: `useFormRequest`, in `src/components/form/request.ts`, wraps it, and `request.send` awaits it and returns the outcome.
   A refusal that neither the password nor another press can mend closes the dialog, and `SettingsForm` shows it: a refused setting at its field (`request.take`), any other under its buttons.
   The options `SettingsForm` gives the hook store the answer as the settings read (`setQueryData`), so the page shows the save at once, and mark what else a save changes, e.g. Registration's status, out of date with `invalidateQueries`, so Registration reads it again before it next draws.
6. **The API operation.** The hook calls `saveSystemEmail` in `src/api/generated/amplop.ts`, which sends `PUT /api/v0/system-email` (Save System Email Settings) through `transport`, in `src/api/transport.ts`.
7. **The test.** `src/features/identity/system-email/page.browser.test.tsx` opens the page with `appRouter` on a `fakeServer`.
   Its test "saves only, closes the form, and gives focus back to Edit settings" follows this path.

### A mail action: Archive from a row

Mail's actions take another path (`AGENTS.md` "Reading and writing data" has the rule).

1. **The address.** `/mail/inbox` is `src/routes/_app/_mail/mail/$place.tsx`, whose `params.parse` refuses a name that is no place.
   For the Inbox, with no account in its address, its loader reads nothing; a label's page reads the member's places with `cachedRead`.
2. **The page.** `PlacePage`, in `src/features/mail/conversations/place-page.tsx`, draws `ConversationList` beside the reading pane.
3. **The data.** `ConversationList`, in `src/features/mail/conversations/list.tsx`, reads its rows with a live query over the conversations of `mailData`, in `src/features/mail/conversations/mail-data.ts`.
4. **The press.** `RowActions`, in `src/features/mail/conversations/row.tsx`, offers what `actionsFor`, in `src/features/mail/conversations/rules.ts`, gives.
   `ConversationGrid`, in `src/features/mail/conversations/grid.tsx`, draws the rows of a place and of a search, and Archive calls the `act` that `useAct`, in `src/features/mail/conversations/act.ts`, returns to it.
5. **The action.** `useAct` calls `perform`, in `src/features/mail/conversations/perform.ts`, which shows the Undo and says why a refused action failed.
6. **The write.** `perform` calls `runAction`, in `src/features/mail/conversations/actions.ts`.
   It shows the change in the rows and the unread counts at once, through `createGuesses` in `src/features/mail/conversations/guesses.ts`, which draws what `guess` and `countChanges` in `src/features/mail/conversations/rules.ts` work out.
   It sends the request once every change of the member's before it is settled, and keeps the rows the server answers with.
7. **The API operation.** `send`, in the same file, calls `applyConversationAction` in `src/api/generated/amplop.ts`, which sends `POST /api/v0/conversations/actions` (Apply Conversation Action) through `transport`.
8. **The test.** `src/features/mail/conversations/list.browser.test.tsx` opens the Inbox with `appRouter` on `mailApi`.
   Its test "archive a row with an Undo, focus going to the row that took its place" follows this path.

## Routes

Each file in `src/routes` is one route.
`pnpm dev` and `pnpm build` regenerate `src/routeTree.gen.ts` from them.
That file is committed so type checking works on a fresh clone.

Pages sit under layout routes, whose names start with `_` and add nothing to the address.
Each guard runs in `beforeLoad`, before anything draws; `_app`'s reads the session through `readSession`, or `heldSession` once the app is open, and the guards and pages under it use what it read.
Parts of the frame that only show who is signed in look at the cache (`useSignedInSession`); what must notice a change while it is open, e.g. `SetupReminder`, reads the server again as the window regains focus (`useLiveSession`), and a page that needs its own read, e.g. Security, uses `useGetCurrentSession`.

| Route                          | Pages                                            | Guard                                                                                                                                                                                                           |
| ------------------------------ | ------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `_app`                         | Everything signed in                             | No session: `/sign-in?redirect=<address>`, which returns there after sign-in                                                                                                                                    |
| `_app/_mail`                   | `/mail/<place>`, `/mail/outbox`, `/compose`      | None; the mail frame (`/compose` opens the compose window and redirects to the Inbox)                                                                                                                           |
| `_app/settings`                | `/settings/<page>`                               | None; the settings frame                                                                                                                                                                                        |
| `_app/settings/_admin`         | Members, Registration, Maintenance, System email | A member gets Page not found                                                                                                                                                                                    |
| `_app/settings/restore-notice` | What to check after a restore from a backup      | An administrator during a maintenance that a restore started; anyone else goes to Settings, but a page that is open as maintenance ends stays                                                                   |
| `_auth`                        | Signed-out pages                                 | None; the logo over one column                                                                                                                                                                                  |
| `_auth/sign-in`                | Sign-in                                          | A signed-in member goes to `/`, or gets the form with `prompt=login`; a failed check shows the form                                                                                                             |
| `_auth/two-factor-setup`       | Turn on two-factor authentication                | No session: `/sign-in`, which keeps the page the sign-in was for; an account amplop does not offer it to, or that maintenance keeps out, or whose two-factor status can't be read: the page the sign-in was for |

### Entry addresses

The server links a fixed set of web addresses in emails and redirects; `../AGENTS.md` "API contract" lists them.
The pages that take an emailed link's secret, e.g. `/verify-email`, are pages under `_auth` with no guard, so they work signed in or out, and so do Register and Forgot password.
The app's links to sign-in, and the emails', carry `prompt=login` (`signInAsked`, whose comment says why and names the exception).
`/security` and `/connected-accounts` are routes that only redirect into settings, so the server never follows the settings' layout.
`src/entry-paths.browser.test.tsx` lists every entry address and fails when one stops being a page.

### When a session ends on an open page

One rule answers every 401 amplop itself gives a signed-in page.
These give it:

- `transport` tells each listener registered with `onUnauthorized` of each such 401, before the caller sees the failure.
- `watchSessionEnd`, which `buildRouter` starts, hears it and acts only while the router shows a page under `_app` or `/two-factor-setup`; its doc comment says what it does with work held or not, and while a Sign out waits.
- Work is held (`useUnsentWork`) by an active `LeaveWarning` whose `onSessionEnd` is `"stay"`, or by a compose window that would lose its message; `SessionEndedBanner` then says why the page stayed.
  The same call gives every Sign out what it asks about that work (`signOutQuestion`).
- A Sign out (`useSignOut`) leaves the page itself, also when its answer was lost and the session turns out to have ended.
  The page goes with its data, as it does when a session ends with nothing held (`openSignIn`).
  After a Sign out sign-in's guard does not ask who is signed in; after a session that ended by itself it does, since another tab may have signed in since.
- While work is held, or a Sign out waits, a loader's 401 shows `RouteError`'s signed-out view.

The browser's tabs share one session, so a tab tells the others when it signs out, when a sign-in or a password reset worked or might have, and when it ends with nothing held (`clearAccountData`).
After a sign-out a signed-in page there is gone, and the tab opens the start page in place of its address (`startOver`).
After anything else it is covered until the server says who is signed in: the same member gets it back, for another member it is gone, and with nobody signed in the rule above applies (`watchOtherTabs`).
A tab's own read of the session that names another member does the same, for news that never came.
A sign-in or a password reset answered only after a signed-in page has opened in its own tab, e.g. from the logo, takes that page away too, whoever is signed in now (`watchOtherTabs`).
One that amplop refused because it is starting or updating changed no session, so it leaves that page.
While sign-in opens after the page has gone, there is nothing to cover, so any news but a sign-out starts the load again, and no page opens over another member's session; after a Sign out in this tab no news does anything, since that sign-in does not ask who is signed in.
A page anyone may open stays with what it reads itself; what else the tab holds of the first member goes once they sign out there, sign-in's way back to their page included, or once a read of the session names another member.

`src/session-end.browser.test.tsx` tests the rule, `src/sign-out.browser.test.tsx` what a Sign out does, and `src/other-tabs.browser.test.tsx` what the other tabs do; `e2e/app.spec.ts` signs out with two real tabs open.
`AGENTS.md` "Reading and writing data" says what a page does with a 401.

Accepted, and what would reopen each:

- Sign-in does not say the session ended when its tab loads anew, e.g. on a reload, or after another tab's sign-out.
  Every 401 for a missing session has the same problem type, so a new document cannot tell an ended session from a first visit.
  Reopened when the server gives an ended session its own problem type.
- While a page is kept signed out, pages the tab already read still open from memory, under the banner.
  A revocation stops new data, not what this tab holds, and closing the tab ends it: every signed-in answer is `no-store`, so nothing stays on disk.
  Reopened by a promise that revoking a session hides what its tab holds.
- A tab that keeps its page tells no other tab, and each finds out from its own next read.
  Reopened by a report of a tab that acted on a session another tab had already seen end.
- In a tab whose member is gone, Back and the browser's history can still show the older addresses, e.g. a search's words.
  No page can clear them ([MDN, `Window.history`](https://developer.mozilla.org/en-US/docs/Web/API/Window/history)).
  Reopened when browsers let a page do so.
- After a session that ended by itself, sign-in opens the address the tab had for whoever signs in there, so that the member gets their place back, until a member signs out in another tab.
  A sign-in already sent by then, and Back to an older sign-in, still open it.
  Reopened by a report of someone who landed on what another member did.
- Typed text goes without a question once another tab signs out or signs in as another member, or a sign-in or a password reset in its own tab is answered under it: no answer to a question could keep it.
  Reopened when the server saves a message as a draft.
- The rule runs inside the failing request, before its caller.
  That is harmless while sign-in's navigation supersedes the failed load.
  Reopened by a caller that must act on a 401 before the rule does.
- A slow request from a member who just signed out could end a new member's page until the request times out (`requestTimeoutMs`), and signing in again takes longer than that.
  The new member stays signed in, since a refusal leaves the cookie as it is, so sign-in's guard finds them and opens the start page.
  Reopened when signing in gets faster than that limit.

### While amplop starts or updates

A copy of amplop that is starting or updating answers what the app asks of the API, the health check aside, with the problem `updating`, which says that it did not handle the request (`../docker/README.md`, "When amplop is not ready").
The app only follows that answer and never decides by itself that amplop is updating.
These give one behaviour, so no page handles an update itself:

- `transport` hears the answer and tells `src/api/updating.ts`, which holds what the tab knows and asks the ready check until amplop is ready.
  Meanwhile a read waits in `transport`, and a write waits only until the page says that amplop is updating, or for about as long after its own first refusal (`shownAfterMs`), then fails with amplop's refusal; a look that a member waits for, e.g. at the session after a lost Sign out, waits as long as a write.
  Both go out by themselves if amplop is ready by then, so nobody notices an ordinary restart.
- `writeOptions` lets a write stop waiting for its callbacks' rereads once the page says so, or maintenance holds them, and keeps the error of an earlier try that was lost.
- `UpdatingBanner` says it above every page: in the app's frame, the signed-out layout, and a compose window that covers the page.
  Where no layout is drawn yet, `RoutePending` draws `UpdatingPage` instead, and so does the root's cover after another tab's news.
- `cachedRead` answers from memory, so a page already read still opens.
  One opened from outside the signed-in app waits where the session may be another member's by now (`readSession`).
- `HtmlBody` starts no frame until amplop is ready, and a body that failed asks the ready check; its comments say why.
- `watchReadiness`, which `buildRouter` starts, reads again what failed before the app knew, once amplop is ready.

The Go server sends a page of its own for a page load under `/api` meanwhile, with a copy of `UpdatingPage`'s look, words, and time (`src/updating-page.browser.test.tsx` compares them).

`src/updating.browser.test.tsx` tests the behaviour through the app's pages, `src/api/updating.test.ts` when it starts, changes, and ends, and `src/sign-out.browser.test.tsx` what a Sign out does then.

Accepted, and what would reopen each:

- A proxy that keeps the ready check from amplop holds an open page under the banner until it is loaded again, which works once amplop is ready.
  `../docker/README.md` asks a proxy to pass it on.
  Reopened by a report of a banner that stayed.
- Behind a proxy with several copies of amplop, a read waits with nothing said for as long as its own request reaches a copy that updates and the ready check one that is ready.
  A proxy set up as `../docker/README.md`, "Upgrading several copies", says does that only until its next check.
  Reopened by a member whose page went on loading through an update.
- A first load whose first read meets no amplop at all, e.g. between two tries of an update that fails, shows "Couldn't load this page": only amplop's own answer says that it is updating.
  Reopened by a member who met it during an update.
- After amplop is switched off for good during an update, an open tab goes on saying that it is starting or updating for as long as `longAfterMs`.
  Reopened by a member who waited for one.
- A laptop or a phone that wakes between two tries of an update that fails can say that amplop isn't answering until amplop's next answer.
  Reopened by a member who took it for an outage.
- A write pressed just after amplop became ready, before the tab's next question, is refused.
  Reopened by a member who took the refusal for a fault.
- A refusal stays once amplop is ready, under its form or its button, until its next press at the latest, or in a mail action's toast until it is closed, so it can still say that amplop is updating.
  It also says that nothing was changed, and a form that lost it would look saved.
  Reopened by a member who went on waiting because of one.
- A write that worked just before an update lets its button go once the banner shows, and the page keeps the old state until amplop is ready, e.g. a message that still offers Dismiss.
  Reopened by a member who pressed twice.
- A conversation opened during an update stays unread, with nothing said: marking it read is a write that nobody pressed, and it is not tried again.
  Reopened by a member who looked for mail they had read.
- "Try again" on a Sign out whose answer was lost says "You're still signed in" while amplop is updating, though the first try may have worked.
  Reopened by a member who found that they were signed out.

### While maintenance keeps a member out

An administrator can use amplop during maintenance; a member's session stays, and amplop refuses what it asks with the problem `session-on-hold` (`../AGENTS.md`, "API contract").
The page and what was typed stay, and the tab goes on by itself once maintenance ends, much as during an update.
`src/api/updating.ts` holds this in the same store, as the state "maintenance", since a tab waits for one or the other:

- Alike: a read waits in `transport`, a banner says why, `HtmlBody` starts no frame, and the tab asks by itself, also as it shows again.
- A write fails at once: maintenance can last hours, so nothing goes out later by itself.
- The tab asks `GET /api/v0/maintenance`, not the ready check, which says ready meanwhile, and has no stage for a wait that takes long.
- An update takes over, and only its words show; afterwards the next refusal, or a session read that still says `keptOut`, brings maintenance back (`useWatchMaintenance`).
- At the end the tab reads the session again (`watchReadiness`), and a tab whose member left stops waiting (`leaveMaintenance`), or an administrator who signs in there next would read the member's words.
- A member who loads amplop meanwhile has no page to keep, so they meet `MaintenanceCard` in place of the app (`src/routes/_app.tsx`), which decides it once, as the app opens: later it would take the place of an open page.

A visitor's form refused for maintenance, with the problem `under-maintenance`, shows its refusal and starts none of this.
`src/maintenance.browser.test.tsx` tests the behaviour through the app's pages.

Accepted, and what would reopen each:

- An attachment pressed during maintenance does nothing on the page, as during an update: the browser loads it, not `transport`.
  Reopened by a member who took it for a fault.
- A tab that stays in view beside another window learns late that maintenance started.
  A member's learns it from its next request, or when it is looked at again.
  An administrator's, which no request tells, learns of a start or an end only when it is looked at again, or on a page that reads the session itself, e.g. Maintenance.
  Reopened by an administrator who acted on an old banner.

## Checks and tests

From `web`, check formatting, lint rules, and types in one command, or fix what can be fixed automatically:

```sh
pnpm check
pnpm fix
```

Formatting uses Oxfmt's defaults.
Lint rules and their reasons are in `config/lint.ts`.
`pnpm lint`, which `make lint` runs, checks lint rules and types without formatting.

To format on save and see lint errors while typing, install the Oxc extension in your editor (VS Code: `oxc.oxc-vscode`; others: <https://viteplus.dev/guide/ide-integration>).

The project uses TypeScript 7.
If your VS Code still checks types with TypeScript 6, install the `TypeScriptTeam.native-preview` extension.

Tests use [Vitest](https://vitest.dev), included in Vite+.
They run in two Vitest projects, set in `vite.config.ts`; the file names each takes are in `config/test-code.ts`:

- `unit`: runs in Node, for code without a page.
- `browser`: runs in a real Chromium that [Playwright](https://playwright.dev) drives ([Vitest browser mode](https://vitest.dev/guide/browser/)), for components and anything that needs focus, pointer events, layout, or storage.

`e2e/` holds the built-app check, which `make check-app` runs with Playwright Test and `pnpm test` leaves out.

The browser project and `make check-app` need Playwright's Chromium.
On macOS, install it once per machine, and again after a Playwright upgrade, from `web`:

```sh
pnpm exec playwright install chromium
```

On Linux, Docker must be running: each run starts Playwright's image, connects to the Chromium in it, and removes the container when it ends (`src/test/test-browser.ts`, which says why).
The unit project needs Docker there too, for that file's own test.
The first run downloads the image, about 1 GB; each Playwright upgrade downloads a new one and leaves the old one, 3.65 GB on disk (1.66.0, December 2026), until you remove it with `docker image rm`.
The first run also leaves a Docker network, `amplop-test-browser_default`, which later runs use again.
In the container the browser's time zone is UTC, as on GitHub's runner.

To use this machine's own Chromium on Linux, e.g. to watch a test, install it with the command above and set `TEST_BROWSER=local`:

```sh
TEST_BROWSER=local pnpm exec vp test run src/lib/theme.browser.test.tsx --browser.headless=false
```

A container that starts or stops on the machine during such a run can fail it.

Run every test, one project, or one file:

```sh
pnpm test
pnpm exec vp test run --project browser
pnpm exec vp test run src/lib/theme.browser.test.tsx
```

`make check` runs both projects, headless.
`pnpm exec vp test list` prints every test's title without running a test.

### A browser test

A browser test renders with `render` from `vitest-browser-react`, finds elements with `page`, and acts with `userEvent` from `vite-plus/test/browser/context`, which sends real browser input.
It says where a thing is drawn, or what has focus, with the matchers in `src/test/layout.ts`, and sets the window to a size in `src/test/viewport.ts`.

Scroll a virtualized list with the keyboard, e.g. End, unless the test is about a member's own scroll, e.g. to half of a row: that one sets the box's `scrollTop`.

### Which harness a test uses

`AGENTS.md` "Which harness a test uses" says which a test takes; the doc comments of `appRouter`, `stubRouter` and `testQueryClient` say how to use each.
A component's test that needs no router renders it with `render`, or with `renderWithQueries` when it reads the API.
Only the transport's own tests build a `QueryClient` themselves, from the options they test.

### Faking the API

A test fakes the API by faking `fetch`, with the fake server in `src/test/server.ts`.
Only the transport's own tests, and the test of the Go server's page for a copy that is not ready, stub `fetch` by hand.

```ts
const server = fakeServer(memberSession);
server.on("GET", "/api/v0/places", () => data({ places: [] }));
server.on("POST", "/api/v0/connected-accounts/{id}/sync", ({ params }) =>
  params.id === "2"
    ? problem(429, "/api/v0/problems/sync-throttled", { retryAfter: 30 })
    : data(sync),
);
const router = await appRouter("/mail/inbox", server);
```

A handler returns a response, e.g. `data(value, status)` or `problem(status, type, more)`, and may await `held()` or call `lose()`.
`fakeServer(session)` takes the session the API answers with, e.g. `memberSession`.
`atGateway`, `keepSilent`, `codeEveryAnswer`, `connection`, the browser's connection to it, and `copyThatUpdates`, a copy of amplop that starts or updates, stand in front of the server, so they also work while nobody is signed in, when it answers 401 before any route.
The doc comments of `Server`, `fakeServer`, and each of these helpers say what it does.
`appRouter` installs its server; another test calls `server.install()`.

Mail pages use `mailApi`, which answers mail's operations as the server does, on a fake server of its own: `appRouter(address, api.server)`.
Its factories build the values several test files need: `conversation(n)`, `listedAccount(id, email)`, `message(row)`, and `outgoingMessage()`.

### Setup and cleanup

Cleanup is central (`AGENTS.md` "Setup and cleanup").
Four test files are the exception: each calls `vi.restoreAllMocks()` or `vi.unstubAllGlobals()` itself, to put a real global or method back before its test ends, because something reads it before the next test: `src/lib/local-store.browser.test.tsx` (the cleanup after each test, in `src/test/browser-setup.ts`, clears the real `Storage`), `src/root.browser.test.tsx` (React Aria rereads the browser's language), `src/features/mail/conversations/folds.browser.test.tsx` (the same cleanup clears the real `sessionStorage`), and `src/components/ui/alert-dialog.browser.test.tsx` (the fake clock waits for a real frame).

### Time

A test that uses the fake clock (`src/test/clock.ts`):

```ts
const clock = fakeClock();
const reads = serve({ outbox: [[sending], [sent]], message: [sending] });
const { result } = await read();
await expect.poll(() => result.current.message?.status).toBe("sending");

await clock.advance(sendPollMs);
await expect.poll(() => result.current.message?.status).toBe("sent");
// Nothing is read again once the send ended.
await clock.advance(sendPollMs);
expect(reads.outbox).toBe(2);
```

The last two lines above prove that nothing happened.
`fakeClock`'s doc comment says what it fakes, what `advance` waits for, and what a test author must know in browser mode.

## Styling and components

How screens look, are laid out, and are worded (tokens, components, layout, patterns, wording, known limits) is in [DESIGN.md](DESIGN.md); read it before changing any screen.

Styling uses [Tailwind CSS](https://tailwindcss.com): utility classes in `className`, generated from `src/styles.css`.
`pnpm fix` sorts them in Tailwind's recommended order.
For class autocomplete, install the Tailwind CSS IntelliSense extension (VS Code: `bradlc.vscode-tailwindcss`).

UI components come from [shadcn/ui](https://ui.shadcn.com)'s React Aria flavour (`aria-nova` in `components.json`): most are styled [React Aria Components](https://react-aria.adobe.com) parts.
Its CLI copies each component's source into `src/components/ui`, where it becomes our code to edit; there is no component library to upgrade.
The theme (tokens, fonts, dark mode) is in `src/styles.css`.
Add a component, then format it, with one command from the repository root:

```sh
make web-add-ui NAME=dialog
```

Imports starting with `@/` point into `src`, e.g. `@/components/ui/button` is `src/components/ui/button.tsx`.

## API client

The browser calls Go through a client generated from the committed OpenAPI document.
After changing `api/generated/openapi.json`, regenerate the client from `web`, then check it:

```sh
pnpm generate
pnpm check
```

If a contract change breaks code that uses the client, e.g. a renamed field, `pnpm check` reports it there.

## Errors

A failed call throws `ApiError`; its doc comment, `ErrorFacts` and `ApiErrorKind` say what it holds.
`userMessage` words a failure for the member, and `failureMessage` one whose feature has its own advice for an unknown outcome.
`uncertainOutcome` says whether a write's outcome is unknown; its doc comment says when it is.
`src/zod-config.ts` gives every Zod check the app's own words, which `validationMessage` writes.

## Reading data

Components call the API through generated [TanStack Query](https://tanstack.com/query) hooks, e.g. `useGetHealth()`.
Query sends the request, caches the result, tracks loading and errors, and by default refetches a read that is out of date when the browser tab regains focus, unless the read sets `refetchOnWindowFocus: false`.
Transport sends each attempt once, but one that amplop did not handle because it was starting or updating, and a read refused because maintenance keeps the member out, which it sends again; `retryOptions`, `writeOptions` and `requestTimeoutMs` say how a read and a write are tried again, and these tests hold the waits and limits: `src/api/retry.test.ts`, `src/api/timeout.test.ts`, `src/api/offline.test.ts`.

Under `pnpm dev`, a page sends each read twice and cancels the first: React's development mode mounts every component twice to expose bugs.
The `pnpm build` output sends it once.

## Forms

Forms use [TanStack Form](https://tanstack.com/form) through the app's kit in `src/components/form/`: `useAppForm`, built with [`createFormHook`](https://tanstack.com/form/latest/docs/framework/react/guides/form-composition), renders each field as a field kind and the form as `form.Form` with a `form.SubmitButton`.
`src/features/identity/auth/sign-in-form.tsx` is the example:

```tsx
const create = useCreateSession({ mutation: { gcTime: 0 } });
const request = useFormRequest(create, ["email", "password"]);
const form = useAppForm({
  defaultValues: { email: "", password: "" },
  ...request.options(SignInSchema),
  onSubmit: async ({ value, formApi }) => {
    const sent = await request.send(formApi, value, { data: SignInSchema.parse(value) });
    // Left out here: a lost answer, after which the form looks the session up.
    if (sent.outcome !== "done") return;
    // Still submitting until the next page shows.
    await onDone();
    create.reset();
    formApi.reset();
  },
});

<form.AppForm>
  <form.Form label="Sign in">
    <form.AppField name="email">
      {(field) => <field.EmailField label="Email address" autoComplete="username" />}
    </form.AppField>
    <form.AppField name="password">
      {(field) => <field.PasswordField label="Password" autoComplete="current-password" />}
    </form.AppField>
    <form.SubmitButton working="Signing in...">Sign in</form.SubmitButton>
    <RequestError
      errors={request.summary((err) => failureMessage(err, signInUncertain))}
      requestId={request.reference}
    />
  </form.Form>
</form.AppForm>;
```

- **Checks.**
  The schema extends the generated one, e.g. `NewSession`, and adds `emailAddress` to an email field: the contract's `idn-email` gets no generated check.
  `request.options` runs the check from the first submit, then on every change, so errors appear after a submit and update as the member types.
- **Sending.**
  `request.send` awaits the generated mutation hook's `mutateAsync`, and `onSubmit` awaits `send`, so TanStack Form's `isSubmitting` lasts as long as the request, and on sign-in until the next page shows: the fields lock, the button shows its `working` words and ignores presses (React Aria's `isPending`), and `Form` ignores Enter.
  `Form`'s doc comment says where focus goes on a submit.
- **Request failures** stay in the mutation (`create.error`), and an edit clears one (`request.options`).
  `request.summary` builds what `RequestError` shows, from a function that words the failure.
- **Field kinds** are the members of `fieldComponents`.
- **Several submit buttons**, e.g. "Save and send test" and "Save only", each name an `action`, with `onSubmitMeta` as the default; `Form`'s and `SubmitButton`'s doc comments say how `onSubmit` gets it and which button shows its `working` words.
- **A new field kind** goes in `src/components/form/fields.tsx` with its first form: render the control through `FieldFrame` for a stacked field, or `RowFrame` for a message editor's row.
  A React Aria control that holds its own label, as `ChoiceField`'s radio group and `SelectField`'s select do, draws its label, description, and errors in a `FieldRoot` of its own.
  Each hands over the control's props (id, name, value, the read-only lock, `aria-invalid`, `aria-describedby`) and a function that sets the value; then add it to `fieldComponents`.
  Its browser test joins `src/components/form/app-form.browser.test.tsx`.
