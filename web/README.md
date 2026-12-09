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
Its walk (`e2e/app.spec.ts`) visits every page but those that need mail, and fails on anything blocked on them; after a change to a conversation, the outbox, or compose with an account, check its console in the built app by hand.
`AGENTS.md` "Under the Content-Security-Policy" says what the policy lets through.

## Vite+

The app uses [Vite+](https://viteplus.dev), whose `vp` command runs Vite.
It is installed with the other dependencies, so the `pnpm` scripts need no global install.
Vite+ replaces the `vite` package with its own copy and includes Vitest; `pnpm-workspace.yaml` pins all three, with Vitest's Playwright browser provider, `@vitest/browser-playwright`, and the four must change together.
To upgrade, change the `vite-plus` version there, run `pnpm install`, then `pnpm exec vp migrate` to move `vite` and `vitest` to the versions it includes, and set `@vitest/browser-playwright` to the same version as `vitest`.

## Source layout

Code for one feature stays together, with its form schemas and tests, and shared code sits in the folder for its job.
A feature's folder sits in one of the server's two areas ([Package layout](../backend/README.md#package-layout)), so a new feature is a new folder in its area.
Lint holds what may import what, and its settings say why (`config/lint.ts`).

```text
src/
  api/          the generated client, the transport, errors, retries, the session
  app/          what is drawn round every page: the shell, the signed-in frame, the settings sidebar
  components/   shared components; ui/ holds the shadcn components, form/ the form kit
  features/
    identity/   accounts, sign-in, two-factor, registration, system email
    mail/       connected accounts and the mail in them
  hooks/        React hooks no one feature owns
  lib/          plain functions that use no React, e.g. dates, recipients, the theme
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
   Two layout routes guard it first: `src/routes/_app.tsx` reads the session with `readSession`, and `src/routes/_app/settings/_admin.tsx` throws `notFound()` for a member.
2. **The data.** In the route file, `systemEmailLoader` is `cachedLoader` over `getGetSystemEmailQueryOptions`, so the page draws with the settings read.
   The route hands the answer to the page as `loaded`.
3. **The page.** `SystemEmailPage`, in `src/features/identity/system-email/page.tsx`, reads the same query with `useGetSystemEmail`, so a later save shows in place.
4. **The form.** `SettingsForm`, in `src/features/identity/system-email/settings-form.tsx`, is built with `useAppForm`.
   `settingsSchema`, in `src/features/identity/system-email/settings-schema.ts`, adds the rules between fields, and `request.check` runs it.
5. **The write.** `useSaveSystemEmail` is the generated mutation hook.
   `useFormRequest`, in `src/components/form/request.ts`, wraps it, and `request.send` awaits it and returns the outcome.
   The options `SettingsForm` gives the hook store the answer as the settings read (`setQueryData`), so the page shows the save at once, and mark Registration's status out of date with `invalidateQueries`, so Registration reads it again before it next draws.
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
   Archive calls the list's `rowAction`, which runs `act` from `useAct`, in `src/features/mail/conversations/act.ts`.
5. **The action.** `useAct` calls `perform`, in `src/features/mail/conversations/perform.ts`, which shows the Undo and says why a refused action failed.
6. **The write.** `perform` calls `runAction`, in `src/features/mail/conversations/actions.ts`.
   It changes the rows and the unread counts at once, by `guess` and `countChanges` in `src/features/mail/conversations/rules.ts`, then sends the request and keeps the rows the server answers with.
7. **The API operation.** `send`, in the same file, calls `applyConversationAction` in `src/api/generated/amplop.ts`, which sends `POST /api/v0/conversations/actions` (Apply Conversation Action) through `transport`.
8. **The test.** `src/features/mail/conversations/list.browser.test.tsx` opens the Inbox with `appRouter` on `mailApi`.
   Its test "archive a row with an Undo, focus going to the row that took its place" follows this path.

## Routes

Each file in `src/routes` is one route.
`pnpm dev` and `pnpm build` regenerate `src/routeTree.gen.ts` from them.
That file is committed so type checking works on a fresh clone.

Pages sit under layout routes, whose names start with `_` and add nothing to the address.
Each guard runs in `beforeLoad`, before anything draws; `_app`'s reads the session through `readSession`, and the guards under it use what it read.

| Layout route           | Pages                                       | Guard                                                                                                                                                 |
| ---------------------- | ------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `_app`                 | Everything signed in                        | No session: `/sign-in?redirect=<address>`, which returns there after sign-in; an administrator without two-factor authentication: `/two-factor-setup` |
| `_app/_mail`           | `/mail/<place>`, `/mail/outbox`, `/compose` | None; the mail frame (`/compose` opens the compose window and redirects to the Inbox)                                                                 |
| `_app/settings`        | `/settings/<page>`                          | None; the settings frame                                                                                                                              |
| `_app/settings/_admin` | Members, Registration, System email         | A member gets Page not found                                                                                                                          |
| `_auth`                | Signed-out pages                            | None; the logo over one column                                                                                                                        |
| `_auth/_signed-out`    | Sign-in, Forgot password, Register          | A signed-in member goes to `/`; a failed check shows the page                                                                                         |

### Entry addresses

The server links a fixed set of web addresses in emails and redirects; `../AGENTS.md` "API contract" lists them.
The pages that take an emailed link's secret, e.g. `/verify-email`, are pages under `_auth` with no guard, so they work signed in or out.
`/security` and `/connected-accounts` are routes that only redirect into settings, so the server never follows the settings' layout.
`src/entry-paths.browser.test.tsx` lists every entry address and fails when one stops being a page.

### When a session ends on an open page

One rule answers every 401 a signed-in page gets.
These give it:

- `transport` tells each listener registered with `onUnauthorized` of each 401, before the caller sees the failure.
- `watchSessionEnd`, which `buildRouter` starts, hears it and acts only while the router shows a page under `_app` or `/two-factor-setup`; its doc comment says what it does with work held and without.
- Work is held (`useHeldWork`) by an active `LeaveWarning` whose `onSessionEnd` is `"stay"`, or by a compose window that would lose its message; `SessionEndedBanner` then says why the page stayed.
- While work is held, a loader's 401 shows `RouteError`'s signed-out view.

`src/session-end.browser.test.tsx` tests the rule.
`AGENTS.md` "Reading and writing data" says what a page does with a 401.

Accepted, and what would reopen each:

- Sign-in does not say the session ended after a reload, or when another tab's sign-out reloads this one.
  Every 401 has the same problem type, so a reloaded page cannot tell an ended session from a first visit.
  Reopened when the server gives an ended session its own problem type.
- While a page is kept signed out, pages the tab already read still open from memory, under the banner.
  A revocation stops new data, not what this tab holds, and closing the tab ends it: every signed-in answer is `no-store`, so nothing stays on disk.
  Reopened by a promise that revoking a session hides what its tab holds.
- A tab that ends with nothing held tells the browser's other tabs (`clearAccountData`), and each tab showing a signed-in page clears what it holds and reloads, which closes a compose message open in another tab.
  Reopened when the server saves a compose message as a draft.
- A tab that keeps its page tells no other tab, and each finds out from its own next read.
  Reopened by a report of a tab that acted on a session another tab had already seen end.
- The rule runs inside the failing request, before its caller.
  That is harmless while sign-in's navigation supersedes the failed load.
  Reopened by a caller that must act on a 401 before the rule does.
- A slow request from a member who just signed out could end a new member's page until the request times out (`requestTimeoutMs`), and signing in again takes longer than that.
  Reopened when signing in gets faster than that limit.
- When the session ends just as the member moves between pages, the guard and the rule may both open sign-in, and the message shows only if the rule's navigation is last.
  Reopened by a report of the missing message.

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

The browser project and `make check-app` need Playwright's Chromium, once per machine and again after a Playwright upgrade.
From `web`:

```sh
pnpm exec playwright install chromium
```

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

Scroll a virtualized list with the keyboard, e.g. End, which React Aria scrolls itself.

### Which harness a test uses

`AGENTS.md` "Which harness a test uses" says which a test takes; the doc comments of `appRouter`, `stubRouter` and `testQueryClient` say how to use each.
A component's test that needs no router renders it with `render`, inside a `QueryClientProvider` when it reads the API.
Only the transport's own tests build a `QueryClient` themselves, from the options they test.

### Faking the API

A test fakes the API by faking `fetch`, with the fake server in `src/test/server.ts`.
Only the transport's own tests stub `fetch` by hand.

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
The doc comments of `Server`, `fakeServer`, `held` and `lose` say what each does.
`appRouter` installs its server; another test calls `server.install()`.

Mail pages use `mailApi`, which answers mail's operations as the server does, on a fake server of its own: `appRouter(address, api.server)`.
Its factories build the values several test files need: `conversation(n)`, `listedAccount(id, email)`, `message(row)`, and `outgoingMessage()`.

### Setup and cleanup

Cleanup is central (`AGENTS.md` "Setup and cleanup").
Three test files are the exception: each calls `vi.restoreAllMocks()` or `vi.unstubAllGlobals()` itself, to put a real global or method back before its test ends, because something reads it before the next test: `src/lib/local-store.browser.test.tsx` (the cleanup after each test, in `src/test/browser-setup.ts`, clears the real `Storage`), `src/root.browser.test.tsx` (React Aria rereads the browser's language), and `src/features/mail/conversations/folds.browser.test.tsx` (the page gets its real `sessionStorage` back before the test goes on).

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

How screens look, are laid out, and are worded (tokens, components, layout, patterns, wording) is in [DESIGN.md](DESIGN.md); read it before changing any screen.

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
`userMessage` words a failure for the member.
A write whose outcome is unknown is told apart by `uncertainOutcome` and worded by `uncertainMessage`; their doc comments say when.
`src/zod-config.ts` gives every Zod check the app's own words, which `validationMessage` writes.

## Reading data

Components call the API through generated [TanStack Query](https://tanstack.com/query) hooks, e.g. `useGetHealth()`.
Query sends the request, caches the result, tracks loading and errors, and by default refetches a read that is out of date when the browser tab regains focus, unless the read sets `refetchOnWindowFocus: false`.
Transport sends each attempt once; `retryOptions`, `writeOptions` and `requestTimeoutMs` say how a read and a write are tried again, and these tests hold the waits and limits: `src/api/retry.test.ts`, `src/api/timeout.test.ts`, `src/api/offline.test.ts`.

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
  validationLogic: revalidateLogic(),
  validators: { onDynamic: request.check(SignInSchema) },
  onSubmit: async ({ value, formApi }) => {
    const sent = await request.send(formApi, value, { data: SignInSchema.parse(value) });
    if (sent.outcome !== "done") return;
    formApi.reset();
    onDone();
  },
  listeners: { onChange: () => create.reset() },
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
      errors={request.summary((err) => sessionMessage(err, "sign-in"))}
      requestId={request.reference}
    />
  </form.Form>
</form.AppForm>;
```

- **Checks.**
  The schema extends the generated one, e.g. `NewSession`, and adds `emailAddress` to an email field: the contract's `idn-email` gets no generated check.
  `revalidateLogic()` runs the check from the first submit, then on every change, so errors appear after a submit and update as the member types.
- **Sending.**
  `request.send` awaits the generated mutation hook's `mutateAsync`, and `onSubmit` awaits `send`, so TanStack Form's `isSubmitting` lasts as long as the request: the fields lock, the button shows its `working` words and ignores presses (React Aria's `isPending`), and `Form` ignores Enter.
  A submit started from a field moves focus to the button, which stays focusable while pending; after a submit, `Form` moves focus to the first invalid field.
  `send` returns the outcome: `"done"` with the answer, `"refused"` with the `ApiError`, or `"left"` when the form was gone when the answer came (`useMounted`), so a late answer cannot navigate from a page the member has left.
  Code after it acts only on `"done"`, or on `"refused"` for a form-specific end, e.g. an expired link.
  A failure that is not the request's `ApiError` is a fault: `send` throws it, and `Form` shows it on the app's crash screen.
- **Request failures** stay in the mutation (`create.error`), and an edit clears one with `create.reset()`.
  `request.summary` builds the summary under the button from a function that words the failure, which `RequestError` (`src/components/request-error.tsx`) shows as an alert, announced as it appears: the request's message, then rejected inputs no field shows.
  When every rejected input shows on a field, the summary is empty and no request reference shows, since the fields tell the whole refusal.
  `request.reference` is the failure's request reference only for a fault (a 5xx or a lost answer), so a refusal, e.g. a wrong password, shows none.
- **Field kinds** are `TextField`, `EmailField`, `PasswordField`, `ChoiceField`, radios with a line about each, `SelectField`, one choice from a list that opens under it, each option stepped in by its `depth`, and `CodeField`, a one-time code in boxes.
  Each takes a `label` and an optional `description` shown before the control; all but `ChoiceField` also take `optional`, and all but `ChoiceField` and `SelectField` also take `labelAction`, a link or button beside the label, e.g. "Forgot password?".
  `TextField` takes `text="literal"` for a value typed exactly, e.g. a host name, and `inputMode="numeric"` with `width="short"` for a number that names something, e.g. a port; the form keeps it as typed and the schema turns it into the number the API takes.
  `autoComplete="off"`, for a value that is not the member's own, e.g. a mail server's username and password, also asks password managers to stay out; `fields.tsx` says which do.
- **Several submit buttons**, e.g. "Save and send test" and "Save only", each name an `action`; `onSubmit` gets the pressed one's as `meta.action`, with `onSubmitMeta` as the default, and Enter in a field presses the first.
  Only the pressed button shows its `working` words; the others wait.
- **Message editor rows** are `FromField`, the quiet select of the member's connected accounts (a value of 0 while none is chosen, an account whose `allowedActions` lack `send` listed but not choosable, and a `description` under the row); `RecipientsField`, chips by the `isAddress` it is given, with `after` for the row's end and `onTyping` for typed text not yet a chip; `SubjectField`; and `MessageField`, with `focus="mount"` to start in it.
  They render through `RowFrame`: a muted label on the left, a hairline under the row, the error under the value.
  A part several forms share, e.g. both editors' recipient rows, is a `withFieldGroup` over the fields each form names.
- **A new field kind** goes in `src/components/form/fields.tsx` with its first form: render the control through `FieldFrame` for a stacked field, or `RowFrame` for a message editor's row (a React Aria control that holds its own label, as `ChoiceField`'s radio group and `SelectField`'s select do, builds the same parts in its own `Field`); each reads the field from `useFieldContext` and gives the control its id, name, value, lock, `aria-invalid`, and `aria-describedby`, and a function that sets the value; then add it to `fieldComponents` in `app-form.ts`.
  Its browser test joins `app-form.browser.test.tsx`.
