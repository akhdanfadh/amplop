# AGENTS.md for `web/`

How web code and its tests are written.
`../AGENTS.md` holds what crosses the server and the web app, e.g. the API contract and the rules for docs and comments.
Before changing a screen, a component, or interface text, read `DESIGN.md`; `README.md` says how to run, build, and check.

A rule that lint or a test holds is not written here: run `make lint`, do what its message says, and read the comment beside the setting in `config/lint.ts` for the reason.
Two messages need more than they say:

- "JSX nesting depth ... exceeds the configured maximum of 0", in a route file: a route file draws nothing.
  Move the markup into a page in its feature and hand it what the route read as props.
  A new layout route joins `layoutRoutes` in `config/lint.ts`.
- "Imported module should be assigned": an import made only for what a module does as it loads is a decision, and joins that rule's `allow` list in `config/lint.ts` with its reason.

## Files and names

- Keep a feature's folder flat until it needs more structure.
- A file's name leaves out what its folder already says, e.g. `src/features/identity/setup/form.tsx` exports `SetupForm`.
  Keep a name that tells one operation from another, e.g. `src/features/identity/auth/sign-in-form.tsx`.
- The page a feature's folder is named for is `page.tsx`, e.g. `src/features/identity/members/page.tsx` exports `MembersPage`.
  Any other page takes its route's name, e.g. `src/features/identity/password-reset/forgot-password-page.tsx`, or `src/features/identity/auth/sign-in-page.tsx`, whose folder holds more than sign-in.
- A page's file exports only the page and its types.
  Its route's guard and head, and its loader unless the route splits it off, are in the app's first download, and one that imported a value from the page's file would bring the whole page with it.
- Before upgrading `vite-plus` or adding a Vite plugin, read the NOTE comment above `catalog:` in `pnpm-workspace.yaml`.

## Reading and writing data

- `useQuery` is for GET operations, through the operation's generated hook, e.g. `useGetHealth()`, or its generated query options.
- A route's guard or loader reads through `cachedRead`: the cached answer, until a write or a failed read marks it out of date; one that reads another way says why, as `readSession` and the conversation route's loader do.
  A page that cannot draw without a read takes it from its route's loader, made with `cachedLoader`, as its `loaded` prop, and gives its own query `staleTime: loadedFreshMs`, so it does not send the read again as it opens.
  A route with two such reads runs both with `cachedRead` side by side and throws an ended session's 401 before any other failure, as `connectedAccountsLoader` does.
- A write that changes what another read returns marks that read out of date with `invalidateQueries`, and need not read it again itself: the next visit waits for that read.
  A refresh that only polls reads again with `refetchQueries` and marks nothing, as `refreshMail` does.
- A mail action, e.g. Archive, writes through mail's TanStack DB collection with `runAction`, not through its mutation hook, so every list shows the change at once and a refusal puts it back.
  An action the member presses goes through `perform`.
  TanStack DB ships agent guides for its installed version in `node_modules/@tanstack/db/skills`.
- A page never handles a 401 itself: `transport` tells the one session-end rule (`watchSessionEnd`, `README.md` "Routes").
  amplop's own 401 to a read, which `isSessionEnded` tells, is left out of what the page shows; a write the member pressed says why it failed, as any failure does, where the page stays.
- A page never handles a 503 `updating` itself: `transport` holds its reads, and a write's refusal reads as any refusal (`README.md` "While amplop starts or updates").
  After a write, use its own answer, not what its callback stored; a reread you await outside a generated hook goes through `orShown`, and a direct read a member waits for passes `patience: "until-shown"`.
- A page shows a read's failure from `useReadFailure`, never from `read.error`, unless the whole page gives way to "Loading..." or the read already has data; the hook's doc comment says why.
  `ReadError` takes the hook's result as its `failure`, and so does `RefreshError`, which draws it above a settings page's sections; a failure drawn another way has `RetryButton`.
  Two reads under one Try again join their failures with `joinFailures`.
- `ApiError.status` is the actual HTTP status.
  Its optional `problem` is received data; use `status` for request decisions, also beside a problem's type (only `saysSessionEnded` and `challengeEnded` ask a type alone, each saying why), and preserve missing problems as missing.
- A feature with its own advice after a write whose outcome is unknown words the failure with `failureMessage`, not with an `if` on `uncertainOutcome` of its own, unless it looked up what happened (`signOutFailure`).
- After a form's `send`, code acts on `"done"`, or on `"refused"` for what that refusal means to this form, e.g. an expired link; `"left"` means the form was gone when the answer came, and nothing acts on it.

## Routes and links

- A search parameter that only filters a view falls back when it is wrong, e.g. with Zod's `.catch()`, so an old link still opens the page.
  A route that refuses a name in its path throws `notFound()` before the page draws, from `params.parse`, `beforeLoad` or `loader`: thrown while the page draws, it is a crash.
- A React Aria link to a page of the app takes its `href` from TanStack Router's `linkOptions`, e.g. `href={linkOptions({ to: "/mail/outbox/$id", params: { id } })}`; `AppHref` in `src/routes/__root.tsx` says why.
- For a new kind of emailed link, the page's route reads the secret with `useLinkSecret(path)` and draws the page with the secret as its prop and its `key`, as `/verify-email`'s does.
  The path comes from a `path.ts` in the feature.
  The server writes the secret after `#secret=`: `captureLinkSecret` then takes it out of the address before anything is sent.
- A page in a frame registers its outermost element with `useFocusHome`: its home is where the keyboard starts when the page opens.
  Without one the whole page box takes focus.
  What stands for rows that are still loading has `aria-busy`, so focus goes on to them when they come; `aria-busy` anywhere else in the page keeps that wait open too.
- What opens inside a page later than the press that asked for it, e.g. a step once its answer came, takes focus on its title or its one field with `arriveAt`, never `focus()`, so it leaves alone a member who types elsewhere meanwhile.

## Components and styling

- `src/components/ui` is our code: edit a component to pass lint.
  Add one with `make web-add-ui NAME=dialog`, with its first caller, then read it: some registry files lag React Aria.
  A file from the registry keeps its components, restyled to `DESIGN.md`, also one nothing calls yet, so it can be compared with the registry's; a component left out on purpose is named in the file's `DESIGN:` paragraph.
  A file with no caller is deleted.
- Before `shadcn add --overwrite`, which brings the registry's version back, read the component's `DESIGN:` paragraph on its main part, where it has one: it says how ours differs.
- React Aria components take React Aria props: `isDisabled`, not `disabled`; `onPress`, not `onClick`; `isSelected` and `onChange` on a checkbox or switch.
- A button whose write the screen waits for gets `isPending` while it runs, not `isDisabled`: a disabled button leaves the tab order, and a pending one keeps focus and ignores presses.
  Where a confirmation closes at once, the button that opened it gets `isPending`, so focus has a place when the dialog closes.
  A mail action shows its result at once and needs none.
  The pending label says what is running, e.g. "Disconnecting...": React Aria announces the label, not a busy state ([Button, Pending](https://react-aria.adobe.com/Button#pending)).
  It is the verb alone where the button names its object, "Creating..." for "Create account", unless it says something the button does not, e.g. "Opening Google...".
  `Button` draws it from `working`, beside a spinner: draw neither by hand.
  Where its place must keep the room (`DESIGN.md`, "Buttons"), put it in a `KeptPlace` with a `WaitingBox`.
  A button with no words of its own to change, e.g. an icon button, takes `working={null}`.
  Other buttons the write blocks get `isDisabled`.
- No control guards itself against a double click or a double tap: `dropQuickRepeats` drops the second press for every control that acts on a click.
  `src/lib/quick-repeat.ts` has it, and what the exceptions below use.
  A control pressed quickly on purpose spreads `takesQuickRepeats`.
  Action buttons that a pointer sees only on hover, or the element around them, spread `shownOnHover`.
  An overlay that a press outside closes takes `closesOnOutsidePress` as its `shouldCloseOnInteractOutside`.
  A frame's document gets `dropQuickRepeatsIn`.
- `AlertDialog` alone also takes no press by pointer while it has just come up, and does so by itself (`Unread`).
  `DESIGN.md`, "Feedback", says which questions go there.
- A control that can go while it has focus sits in a region with `useFocusHome`.
- A focus ring uses React Aria's `data-focus-visible` and the `focus-ring` utility from `src/styles.css`, never `:focus-visible` on a React Aria part ([shadcn-ui/ui#11258](https://github.com/shadcn-ui/ui/issues/11258)).
  A text field rings on any focus (`data-focused`), a click included.
- A control's label and a standard attribute, e.g. `aria-label` on an icon button, name it.
  Text hidden from sight (`sr-only`) stays only where a thing would otherwise have no name, or where a layout or a kind of pointer hides a word that another shows: no hidden announcement, no extra word after a button's label.
  Nobody checks the app with a screen reader, so such text goes wrong unseen (`DESIGN.md`, "Known limits").
- A class string outside `className`, `cn(...)` and `cva(...)` is kept under a name ending in `Class`, `Classes`, or `ClassName`: lint reads no other.
- A table uses [TanStack Table](https://tanstack.com/table), even for a plain list, so every table shares typed column definitions and cell data, and sorting or paging can be added without a rewrite.
  A table used in one place calls `useTable` directly, with its column definitions and features at module scope in a `columns.tsx` beside it, as `src/features/identity/members` does.
  Values that cells need from the component, such as handlers, go through the table's typed `meta`.
  Move to `createTableHook` once several tables share features or cells.
  The package ships agent guides for its installed version in `node_modules/@tanstack/react-table/skills`.

## Before a screen change is done

- Look at it in both themes, at a 390 px phone width, and in a 1024 px and a 1440 px window.
- Use it with the keyboard only: every control is reachable, the focus ring shows, and Escape closes what opened.
- See the empty, loading, and failure states, not only the happy path.

## Under the Content-Security-Policy

What the policy lets through.
`README.md` "Content-Security-Policy" says which check runs the app under it.

- Scripts: only the build's own files and the shell's inline scripts run.
  No inline event attributes such as `onclick`.
  A `script` in the root route's `head` lands in the shell and is allowed; one in any other route's `head` is added in the browser and blocked.
- Styles: stylesheets and React `style` props work.
  Any `<style>` element, or a `style` attribute in the shell's HTML, is blocked.
  A library that adds its own `<style>` needs its rules in a stylesheet, as `InputOTP` does for input-otp: the policy never changes for a library.
  React Aria's iOS scroll lock adds such a `<style>` while an overlay is open, so an iPhone's console logs a violation.
  Each React Aria overlay that scrolls puts `overscroll-contain` on its scrolling area instead, e.g. `DialogOverlay`.
- Images, fonts, and requests: only amplop's own origin.
  No `data:` URLs, no CDNs, and no calls to other sites.
- Framing: no site, amplop included, may show a page of the app in a frame.
  A page may frame amplop's own URLs; the message view frames a message body (`HtmlBody`), whose response allows it (`../backend/internal/mail/messagecontent/README.md`, "A stranger's HTML").

## Kept in the browser

Any script on amplop's origin can read `localStorage` and `sessionStorage`, and another site cannot ([MDN](https://developer.mozilla.org/en-US/docs/Web/Security/Same-origin_policy#cross-origin_data_storage_access)).
What guards them is what guards the whole page: the Content-Security-Policy above and the message body's frame, which runs no script.
A script that got in could already call the API with the member's session, so a value is kept in the browser by what it would reveal at rest, not to hide it from scripts.
First, what may be kept ([OWASP](https://cheatsheetseries.owasp.org/cheatsheets/HTML5_Security_Cheat_Sheet.html#local-storage)):

- Never a secret: a session, password, code, or key.
  The server keeps the session in an `HttpOnly` cookie, which no script reads.
- A choice, or an ID that means nothing without the API, in `localStorage` for the browser or `sessionStorage` for one tab.
- Text the member wrote or received only in `sessionStorage`, cleared in each tab whose member signed out, was replaced, or lost the session with nothing held, and shown only once the store knows the signed-in member wrote it.
  A tab the browser restores later heard nothing, and keeps its `sessionStorage` until it signs in or closes: harmless for IDs, which match no other member's accounts, not for text.
- A key starts with `amplop-`: every sign-in, sign-out, and ended session removes each such key but the browser's own (`browserKeys`), so a new value is the member's unless it joins that list.
  A value also held in memory, e.g. a collection's rows, empties that copy with `onAccountDataClear`.

Then the way to keep it, by the value's shape:

- Read before the first paint: a plain key that the root route's head script reads, in its own module, as `src/lib/theme.ts` does.
- One value, replaced whole: a plain key through `localStore`; a tab reads it when it loads, and the last write holds.
- Rows changed one at a time: a TanStack DB collection from `localStorageCollectionOptions`, read through a live query.
  In `sessionStorage` the rows are the tab's own, as `src/features/mail/conversations/folds.ts` keeps them.
  In `localStorage`, give it `window.localStorage` itself: each tab then takes the others' writes into its rows, so its next write keeps them, where a whole set written by hand from an old copy would drop them.
  Two tabs writing at the same moment can still lose one change; the collection takes no lock ([TanStack DB](https://tanstack.com/db/latest/docs/collections/local-storage-collection#synchronization)).

## Tests

`README.md` "Checks and tests" says how to run tests and how to use the fake server, the fake clock and the test routers.

### Which harness a test uses

- No test declares an app route again: its id, path, guard, or loader.
  A page's test opens the page through `appRouter`, the app's own router, and fakes only the server, with `fakeServer`.
- A component's test renders the component alone, inside `stubRouter` when it needs a router around it.
  Only a test of the router's own machinery makes up routes, e.g. `src/components/route-states.browser.test.tsx`.

### Time

- A test never sleeps or waits out one of the app's timers in real time: a poll, a delay, a timeout.
  It fakes the clock with `fakeClock()` and moves it.
  The one exception is a click in a dialog that asks a question (below).
  Only the transport's unit tests call `vi.useFakeTimers` themselves, and one browser test that fakes only the date, with its reason beside the call.
- A wait that proves nothing happened moves the clock past where it would have happened, then checks with a plain `expect`.
  It never sleeps: a sleep as long as the app's own window comes up short on a busy machine.
- A test makes a double click with `userEvent.dblClick`, never with two clicks: it counts the second one as a second by itself, however slow the machine is.
  One that closes an overlay, or that holds Ctrl or Cmd, uses `dblClickPlaceOf`, since `dropQuickRepeats` times that one.
  One that must check the page between the two presses sends the second itself, with `detail: 2`, and says why.
  A menu's or a select's button that comes up where the test has just clicked is timed too: the test uses another control first, e.g. fills in a field, or its click may do nothing.
- A click on a button of a dialog that asks a question waits by itself until the dialog takes presses (`unreadMs`).
  Under a fake clock the test first waits for the frame that draws the dialog, `await clock.advance(0)`, then moves the clock, `await clock.advance(unreadMs)`.
- A CSS transition or animation is real time too.
  A test waits for its end by what React Aria marks, e.g. nothing `data-entering` before a size is read, and a position that moves is read inside a retried assertion: a matcher under `expect.element`, or `expect.poll`.
  Escape closes an open tooltip first, and the pointer rests where the last click was, so a test that closes a drawer or dialog it opened by a click presses its button, or moves the pointer away first.

### Setup and cleanup

- Cleanup is central: `src/test/setup.ts`, `src/test/browser-setup.ts`, and the test settings in `vite.config.ts`.
  A test file adds none, and its own `afterEach` holds only what no other file needs, e.g. a class it put on `<html>` or its own module's state.
  `README.md` "Setup and cleanup" names the files that put a real global or method back themselves.
- A test makes its stubs and spies in the test or a `beforeEach`: one made once for the whole file is undone before its first test.

### What a test asserts

A test checks what a member sees or what the server got, so it still passes after a change no member could notice.

- A test finds an element the way a member would: by role and name, by label, or by text.
  A CSS selector is only for something none of these finds, e.g. a scroll container or an element inside a message's frame, and never a Tailwind class; a `data-slot` or another `data-*` mark finds it.
- A test asserts what the screen shows.
  It reads the query cache, a collection, a hook's result, a class, or a library's `data-*` state only where nothing visible says the same fact, e.g. the theme's `dark` class on the page.
- A request count is asserted only where the request is the outcome: a write the server must get once, an `Idempotency-Key`, a read that must not repeat.
  The test names the doc rule it protects when there is one.
- A test reads a style or a position only for a relation or a state that code decides: this fits inside that, this is not covered, this is cut with an ellipsis, this shows only on hover, an unread row is heavier than a read one.
  It never repeats a value the source or `DESIGN.md` states (a colour, a size in pixels, a weight); those are checked by eye.
  A test's own input, a value read from the source, e.g. an imported constant, and a limit of an outside standard, e.g. WCAG's contrast, repeat nothing.
- Two elements are compared with a matcher of `src/test/layout.ts`, e.g. `await expect.element(editor).toBeBelow(message)`, and a missing one is added there once a test needs it.
  Under `expect.element` or `expect.poll` it waits by itself; a plain `expect` is for what must hold at once, or straight after such a wait.
  How far apart two are, or how their sizes compare, is no matcher's: it stays a plain comparison of what `boxOf` returns.
- A yes-or-no state is `toHaveStyle("outline-style: solid")`, as text: an object with a camelCase key fails with a message about a typo.
- A window's width is one of `src/test/viewport.ts`, unless the test is about an exact width.
  Its height is a named one too, or the test's own where it needs a low or a tall window.
- A test's name says the behaviour, not the mechanism: "shows the focus ring after the keyboard, not after a click", not "sets data-focus-visible".

### Where tests live

- A test sits next to the code it tests.
  A page's test sits in its feature's folder, e.g. `src/features/identity/members/page.browser.test.tsx`, or `src/features/identity/password-reset/pages.browser.test.tsx` for a feature's several pages.
- A test of the whole app sits in `src`, and the test kit's own tests in `src/test`.
- Helpers that only one feature's tests use sit in that feature's `test` folder, e.g. `src/features/identity/totp/test/helpers.ts`.

## Comments and lint exceptions

- In `web/`, a doc comment is Markdown prose in a block, `/**` and `*/` on lines of their own even for one line, the form of the "Comments and documentation" section of https://google.github.io/styleguide/tsguide.html without its tags: the types say what a tag would, so none, `{@link}` included.
- Text Markdown would read as markup, e.g. `<body>`, a glob, or a line that starts with `@`, goes in backticks; a declaration's name stays plain.
- A comment about several declarations stays `//`, with a blank line between it and the first, so no hover shows it for that one alone.
- A comment names the declaration it means, not the file it is in; a path is fine where what is meant is no declaration of this code, e.g. a doc, a stylesheet, a config, a test or setup file, a folder, a script, or backend code.
- A doc gives a declaration by its name.
  It adds the file's path where the name alone does not find it: what is meant is a file and no declaration, e.g. a config, a stylesheet, a test file or a folder, or the name is a step of a walk, which gives the file a reader opens next.
  A path is written whole from the doc's own folder, never as a bare file name, and never with a line number.
- A Markdown file under `web/` is written one sentence per line, so a changed sentence is one changed line.
- A lint exception gives its reason on the same line, after `--`:

  ```ts
  // oxlint-disable-next-line no-await-in-loop -- one page at a time.
  ```
