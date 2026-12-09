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

### Reply

A conversation's one reply editor answers a message through Reply to Message.
`ReplyProvider` (`src/features/mail/outgoing-messages/reply.tsx`) holds it around the conversation: which message it answers, in which mode, and the last reply sent.
The conversation view places its pieces: `MessageReplyActions` in each open message's header (Reply, and Reply all when someone else received the message, as icon buttons), `ReplyEditorSlot` below each message, which shows the editor when it answers that message, and `ConversationReply` after the last message: Reply and Reply all for the newest, and the sent reply's status.
The editor is inline on every screen, a phone's too, so an earlier message stays a scroll away while the member writes.
While the editor is open every Reply hides, so the open editor is never replaced or moved, which would remount it and lose its text and Idempotency-Key.
Each piece takes the answered message as an `AnsweredMessage`: a message of Get Conversation (senders and recipients as `{name, address}`, and `sent`, whether its account sent it: it is in that account's Sent mail) plus the conversation's `accountId`.
It reads only the member's accounts, so the conversation view passes a message in as it is.
`replyDefaults` (`reply-defaults.ts`) fills the editor, with table tests:

- From is the account that received the message while its `allowedActions` include `send`; otherwise none is chosen, and From's description names the account that needs reconnecting, or, usable as it is, says the accounts can't send yet (`cannotSendNote`).
- Reply goes to Reply-To, else From; Reply all also copies To and Cc.
  A message the account itself sent is answered to its own To, and Reply all copies its Cc.
- Reply all leaves out the receiving account's address and repeats, comparing addresses in any case and keeping the first spelling.
  The member's other accounts and Gmail aliases stay, since they may want the copy.

The editor is DESIGN.md's message editor card: rows for From (a quiet React Aria `select`, each account by its mark, its address, and the name the member chose), To, and the Cc and Bcc that are filled or added from the To row's buttons, each a `RecipientsField`; then Message, and a bar with Send and Discard.
There is no subject: the server sets it.
A line under From says when the chosen account didn't receive the message, since the reply then starts a new conversation in that account's Gmail.
Focus starts in Message; Ctrl+Enter, or Cmd+Enter on a Mac, sends from any text field, as Send's tooltip says.
It checks, keys, retries, and words its errors as the compose form does, plus a deleted answered message (404 `message-not-found`), which keeps the text to copy.
Discard closes an untouched editor at once and asks first once something was typed, then returns focus to Reply.
Leaving the page asks first (`LeaveWarning`, `components/leave-warning.tsx`, on TanStack Router's `useBlocker`): a link, Back, or Forward opens a dialog, and closing or reloading the tab gets the browser's own question; while sending, or after a try whose answer was lost, it says what it means for the reply.
A step that keeps the address asks nothing, e.g. the compose window's history entry on a phone, which steps past every page's warning (`ignoreBlocker`).
An address typed but not yet a chip counts as typed.
The editor keeps the message it answers until it closes, so a newer message synced meanwhile never changes what is being written.
After Send the editor gives way to the reply's status, from the Outbox's read, drawn as the compose window's (`MessageStatus` look "window") in the reply's bordered card; a failed reread keeps the status, says it may be out of date, and offers Try again.
It has Send again and a link to its Outbox page.
A refused reply's Edit and send opens the editor again with its content and sends the reply again with the member's edits, from its own account, so the copy keeps its threading and the refused one reads Tried again.
The editor keeps its hidden subject, which the copy keeps too.

## Message view

`MessageContentView` (`src/features/mail/messages/view.tsx`) shows a message's content: its bodies one after another, then its attachments, under the header an open message draws (`OpenMessage`, "Conversation view").
Its prop:

- `content`: `pending` while the server fetches a body it has not stored, `error` with a retry, or `success` with the bodies, whether the server blocked remote images in them, and the attachments.
  A plain-text body the server clipped carries `wholeUrl`, which the view offers as "Download the whole text"; a message with no text says so.

Give it a `key` per message, so the next message starts afresh.
Remote images stay blocked for another message's bodies even without one: the view remembers the URLs the member allowed, not a switch.

An HTML body is an iframe whose `src` is the body's URL on amplop's origin.
The server sends it sanitized, with a Content-Security-Policy of its own ([Showing HTML](../backend/README.md#showing-html)).
The frame's `sandbox` (`html-body.tsx`) repeats that policy's: no script runs, links open in a new tab, and the body keeps amplop's origin, so inline images load with the session cookie and the page can read the body's height.
Never give the frame `allow-scripts`: together with `allow-same-origin`, a body could remove its own sandbox.
Never show a body through `srcdoc` or `innerHTML`: it would take the app's policy, which refuses the message's CSS, and in the app's own page its HTML would no longer be isolated.

The frame is as tall as its body, so the page scrolls the message.
`watch` (`frame.ts`) shows the body as soon as its document has been read, without waiting for its images, whose load event a slow remote image would hold back.
From then on a `ResizeObserver` on the body's root and on the frame refits the frame whenever either changes size: images arriving, a `details` element opening, or the frame's width rewrapping it, including mail that fixes its root's width.
Each image that arrives refits it too, since one whose height the mail fixes can widen the body and leave the root's box as it was.
Mail wider than the frame is scaled to fit with CSS `zoom` on the body's root, down to 60%, and then scrolls sideways inside the frame; the width is measured at full size each time, so mail scaled down returns to full size when the frame widens.
The root scrolls sideways even where the mail's own CSS hides its overflow.
It sets the body's `html` and `body` to `height: auto` first, so mail that makes them 100% of the frame, plus padding, fits too.
A frame whose document the page cannot read, or that is not HTML, e.g. an API error, or that is not read within 15 seconds, shows "Could not show this part of the message." with a retry, which returns focus to the frame or the button.
The frame stays white in dark mode, since mail is written for a white page.

When the server blocked remote images, a note says so and offers "Show images", which loads each HTML body again from its second URL, for this view only.
A plain-text body is text, which React escapes, with its line breaks and spaces kept, in its own direction (`dir="auto"`).
`linkify-react` turns its web and email addresses into links; `links.ts` allows `http`, `https`, and `mailto` only, opens an address without a scheme over `https`, and leaves a link with a direction override in it as text, since its text would read differently from where it goes.

Attachments (`attachments.tsx`) are chips that download their file (DESIGN.md "Reading pane").
React Aria's router leaves a link with `download` to the browser, so the part route's address is never taken for a page of the app.
`splitName` (`text.ts`) splits a name into its start, the characters before its extension, and the extension, which give way in that order when the chip is too narrow, the extension never.
The chip gives screen readers the whole name in one piece: the visible parts sit in separate boxes, which Chromium reads with a space between them.

## Conversation view

`ConversationView` (`src/features/mail/messages/conversation.tsx`) shows one conversation as DESIGN.md "Reading pane" describes it.
Its frame, the pinned toolbar, the title, the line under it, and any marks under that, is `ReadingPane` (`reading-pane.tsx`), and each open message is `OpenMessage` (`open-message.tsx`): its header, details, and content, with folding, the message it answers, and its actions as optional props.
The Outbox's reading pane uses both, so an outgoing message reads as a conversation's does; a sender's name shows inside `<bdi>`, so a direction override in a name cannot reorder the address after it.
Its props:

- `subject` and `account` (ID, name, address, colour) for its title, and `messages`, oldest first, as Get Conversation sends them: each message's header fields, its preview, whether it is unread, whether the account sent it (`sent`, in its Sent mail, from any of its addresses), the message it answers (`answers`), and whether it is known to have attachments (`attachments`, a paperclip on its folded row).
  `messages` is undefined until they are read, and `placeholder` shows in their place, under the title; the messages' `Thread` mounts once they come, so which messages start open is decided from them.
- `back`: the way back to the list at the toolbar's start, where one pane shows at a time; `actions`: the conversation's actions at its end.
- `marks`: where the conversation is, e.g. its label chips (`mail/conversations/label-chips.tsx`), under the account line.
- `messageActions(message)`: a message's other actions in its header, after Reply; shown only while the message is open.

The view holds the reply editor's `ReplyProvider` and places its pieces ("Reply"): Reply in each open message's header, the editor below the message it answers, whose row then stays out of "N more messages", and the bottom's Reply after the last message.
An open message that answers one other than the row just above says so, "In reply to Ana Lima on 2 Nov 2026, 9:00 am" (the name in a `<bdi>`), a link that opens that message (out of "N more messages" if it was there), scrolls it to the pane's top, focuses the message itself (its `<article>`, `tabIndex` -1), and flashes it (`flash-selection` in `styles.css`).
The view's `actions` sit in React Aria's `Toolbar`, one Tab stop with arrow keys between its buttons; the bar pins under the pane's top only while it is 20em wide or more, and its scroll padding goes with the pin.
The view takes focus when it opens and scrolls itself, so give it a height, and a `key` per conversation, so folding starts afresh; its scroll padding follows the pinned toolbar's height (a `ResizeObserver`), so nothing focused or scrolled to sits under it.
Each open message loads its content through `useMessageContent` (`content.ts`), so folded messages cost no request; content never goes stale, as a message's never changes, so it is not read again in the background; the content shows in `MessageContentView`, the message view's part below its header.
`toContent` keeps only bodies and files at the API's own addresses.

`foldRows` (`folding.ts`) decides the rows: open, folded, or counted in "N more messages", which gathers only messages the member has not opened or folded.
A message being answered keeps its row, and if sync removes it, the view keeps a row under its key, so React keeps the editor and its text.
Opening, folding, and showing the folded middle move focus to the control that took the place of the one pressed, so focus is never lost.
The subject joins the toolbar when the title passes under it, which an `IntersectionObserver` on the view's own scroll box tells.
The layout follows the pane, not the window, with container queries (`@container`, `@lg:`, 512 px at the default text size).

It shares the mail list's pieces: names and initials (`mail/conversations/people.ts`), the sender's avatar (`mail/conversations/sender-avatar.tsx`), dates and `useToday` (`mail/conversations/dates.ts`), and words such as `subjectText` and "Unknown sender" (`mail/conversations/text.ts`).
The mail's `Reader` (`mail/conversations/reader.tsx`) puts it in the reading pane: it reads Get Conversation and takes the subject and account from the list's row, not as the query's placeholder, which the query drops once a read fails, so the frame stays while the messages load or a read fails, with Try again under the title.
It names the tab, shows Page not found only while nothing is shown (a 404 on a later read leaves a reply being typed in place), and says when the accounts could not be read.
It reads the conversation's row by ID from the mail collection, so an action anywhere shows at once, and marks an unread conversation read once its messages are read and the tab shows.
Its toolbar (`mail/conversations/toolbar.tsx`) offers what `actionsFor` (`mail/conversations/rules.ts`) gives for the conversation in the list it was opened from, and More's Move to and Labels, which open their picker under More (`mail/conversations/label-menu.tsx`), each run by `perform` (`mail/conversations/perform.ts`), which takes an action or changes as they are, e.g. a move to a label with its words, shows its Undo in the Undo bar (`mail/conversations/undo.tsx`), and says why a refused one failed.
Under the title, the label chips (`mail/conversations/label-chips.tsx`) run Archive from the Inbox's and take a label off from a label's.
The labels the pane reads come from the mail it already holds (`useLabelsIn`), so a pane that outlives the member's mail, e.g. as sign-in opens, starts no reads.
An action that takes the conversation out of that list (`leavesList`) goes back to it, through history when a row of it opened the conversation (the row's link sets `fromList` in its history state, or keeps the flag of the open conversation's entry it replaces), else to the list in its place, and asks the list, through `mail/conversations/focus-request.ts`, to focus the row that took its place, or the conversation's own row after Mark unread.
That rule is `useAct` (`mail/conversations/act.ts`), which the list and a search's results run too for a hovered row's actions (`RowActions` in `mail/conversations/row.tsx`): the open row's as the toolbar's, another row's taking focus to the row that took its place at once.
The toolbar, the picking bar, and the row lay out their buttons by one slots module (`mail/conversations/slots.ts`), and a list drops its presses for a double click's time after a row's action (`mail/conversations/press-guard.ts`), so a double press acts once.

A conversation takes actions only while its account's `allowedActions` from the server include `change-mail` (`changersOf` in `mail/conversations/rules.ts`).
`actionsFor` and `targetsOf` leave the others out, so the toolbar, the picking bar, a hovered row, Move to, and Labels follow from them, as does marking read on open; the label chips drop their ×, a row's star becomes a plain mark, and More shows only while it holds something.
A conversation refused as `needs-reconnect` reads the accounts again (`send` in `mail/conversations/actions.ts`), so an account that broke while the page was open loses its actions and the sidebar offers Reconnect.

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

### A browser test

A browser test renders with `render` from `vitest-browser-react`, finds elements with `page`, and acts with `userEvent` from `vite-plus/test/browser/context`, which sends real browser input.
`src/test/browser-setup.ts` loads the app's stylesheet first, so components lay out, hide, and show as they do in the app, and then the app's font: it is declared `font-display: swap`, so text would otherwise draw in a fallback font first and change width when the font arrives, part-way through a test that measures.

React Aria's Virtualizer stops virtualizing, and keeps lists at their top, when `NODE_ENV` is `test`, as Vitest sets it, unless `VIRT_ON` is set; the browser project sets it (`vite.config.ts`), so a list test sees the list as the app has it.
Scroll a virtualized list with the keyboard, e.g. End, which React Aria scrolls itself.

Message bodies for the message view's frame come from `src/test/message-server.ts`, which serves them on the test page's origin with the headers the Go server's body route sends.

### Which harness a test uses

`appRouter(address, server)` (`src/test/app-router.ts`) is the app's router, built by `buildRouter` in `src/router.tsx` as `getRouter` builds the app's, loaded at the address; the test renders it in a `RouterProvider`.
It differs from the app's in three ways: its history is in memory, at the address the test gives; a failed read is not tried again, which would wait 1 s and then 2 s (`src/api/retry.test.ts` holds those rules); and the test mounts it in a `<div>`, not on the document as the app does.
So it renders the root route's `AppShell` without the `<html>` and `<body>` around it: React's own `<body>` there makes a later event loop forever ([react#35480](https://github.com/react/react/issues/35480)), and a hanging test never fails by itself, since its timer runs on the frozen page.
`src/test/app-router.browser.test.tsx` checks that React leaves the page's `<body>` alone; `make` stops the web tests after five minutes.

A component that needs a router around it, for a link, a navigation, or a leave warning, gets one from `stubRouter` (`src/test/stub-router.tsx`).
It renders the component as the page at an address, beside blank pages to leave to, each only a heading with its path, with an optional layout around them, and returns the router, the query client, and the screen:

```tsx
const { router } = await stubRouter(<ComposeForm {...props} />, {
  pages: ["/elsewhere"],
});
await router.navigate({ href: "/elsewhere" });
await expect.element(page.getByRole("heading", { name: "/elsewhere" })).toBeVisible();
```

The stub holds nothing of the app's routes: no guard, loader, search rule, or root component.

A component that needs no router gets none: `render`, inside a `QueryClientProvider` when it reads the API.
With or without the stub, the query client is `testQueryClient()` (`src/test/query-client.ts`), which does not try a failed read again; `stubRouter` makes one unless the test passes its own as `client`.
Only the transport's own tests (`src/api/retry.test.ts`, `timeout.test.ts`, `offline.test.ts`) build a `QueryClient` themselves, from the options they test.

### Faking the API

A test fakes the API by faking `fetch`, with the fake server in `src/test/server.ts`.
Only the transport's tests named above and `src/api/transport.test.ts` stub `fetch` by hand.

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

- `on` answers a method at a path from then on.
  Of two routes that match, the one with fewer parameters answers, then the later one, so a test replaces a route by adding it again.
  To answer once, register with `once`: the earlier route answers again afterwards.
- A handler gets the request (`url`, `params`, the parsed JSON `body`, `headers`) and returns a `Response`, built with `data(value, status)` for the API's `{ data }` or `problem(status, type, more)` for Problem Details with the required members, `Retry-After` from `retryAfter`.
  Its second argument, `earlier`, answers as the route it replaced does, e.g. after a wait.
- To hold an answer, the handler awaits the promise of `held()`, which the test resolves: `const answer = held()`, `await answer.promise` in the handler, then `answer.resolve()`.
  It stands in for `Promise.withResolvers()`, a type error under `tsconfig.json`'s `lib`, which also types the app's code.
  To lose the answer after the server acted, as a dropped connection does, the handler ends with `return lose()`, and `fetch` rejects.
- The server answers as a quiet amplop, one with nothing to report: setup is done, the session read answers its `session`, the member has no connected account and syncing runs, system email is saved and tested (`testedSystemEmail`), and registration is closed.
  Those are the reads the signed-in frame and sign-in make on their own (the sync banner, an administrator's setup reminder, sign-in's registration link), so a test adds only its page's routes; its own route for one of them replaces the quiet answer.
  `memberSession` and `adminSession` are the two sessions; `fakeServer()` without one is a visitor's server.
  `server.session = undefined` ends the session: every operation that needs one then answers a 401 `unauthenticated`.
- `server.requests` holds every request (method, path with search, body, headers).
- `appRouter` installs its server; another test calls `server.install()`, which puts the server in `fetch`'s place.

Mail pages use `mailApi` (`src/test/mail-api.ts`), which holds conversations, accounts, and places and answers mail's operations as the server does, on a fake server of its own: `appRouter(address, api.server)`, and `api.server.on(...)` for a route of the test's own.
Its typed factories build the values several test files need, each taking what varies and the fields to override: `conversation(n)`, `listedAccount(id, email)`, `message(row)` (the one message of a conversation), and `outgoingMessage()`.
`api.messages[row.id] = [message(row)]` gives a conversation's read its messages; a message's content answers as `noContent`, nothing to show, unless the test adds its own route.

### Setup and cleanup

Before every test file, `src/test/setup.ts` loads the app's Zod settings (`src/zod-config.ts`), as `src/router.tsx` does for the app, so a schema's errors read in the app's words in every test.

Cleanup is central (`AGENTS.md` "Setup and cleanup").
Three test files are the exception: each calls `vi.restoreAllMocks()` or `vi.unstubAllGlobals()` itself, to put a real global or method back before its test ends, because something reads it before the next test: `src/lib/local-store.browser.test.tsx` (the cleanup below clears the real `Storage`), `src/root.browser.test.tsx` (React Aria rereads the browser's language), and `src/features/mail/conversations/folds.browser.test.tsx` (the page gets its real `sessionStorage` back before the test goes on).

After each browser test `src/test/browser-setup.ts`, in this order: unmounts what the test rendered; ends the member's data in every query client the harness made, as the end of a session does (`clearTabAccountData`: mail's collections, the undo bar, the folds), and cancels the reads still running (`endQueryClients` in `src/test/query-client.ts`); closes the toasts; sets the connection back online; and clears `localStorage` and `sessionStorage`.
The harness knows the clients `testQueryClient()` made and the client of `appRouter`'s router.
Vitest runs the hooks after a test in reverse order of registration: the file's own, then `browser-setup.ts`'s, then `setup.ts`'s, so the page is gone and its reads are cancelled before the unanswered requests are checked.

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

`fakeClock` fakes `setTimeout`, `setInterval`, and `Date` together, for a browser test or a unit test, and leaves frames (`requestAnimationFrame`), `performance.now`, and microtasks real, since React and React Aria draw on those.
Time then stands still until the test moves it.
`clock.advance(ms)` runs each timer that comes due, in order, and returns once the page has drawn what they changed.
The last two lines above prove that nothing happened.

What a test author must know about a fake clock in browser mode (`clock.ts` says how each was checked):

- Call `fakeClock()` before the test renders.
  A timer the app set on the real clock stays real.
- Only `clock.advance` moves the clock.
  A retrying wait (`expect.element`, `expect.poll`, and `waitFor` and `repeatUntil` from `src/test/wait.ts`) and an action on an element run on the real clock and leave the fake one where it is.
  So a check that a timer fired holds only after the clock moved by the app's own constant, and a check that something has not happened yet needs no margin.
- A zero-delay timer runs on the real clock, as in a browser.
  TanStack Query hands a result to its components through `setTimeout(0)`, so an answer shows while a retrying assertion waits; `clock.advance` waits for one round of them, so a plain `expect` after a read needs `await clock.advance(0)` first.
- A poll that comes due while its read is still running joins that read.
  Between two polls, wait for the first one's answer: what it shows, or `client.isFetching()` back at 0.
- `advance` gives the page a turn after each timer it runs, so a long move across a short interval is slow: 16 s across a 100 ms poll took 0.6 s.
- The transport gives up on a request after 15 s of the fake clock, so an answer held across a longer move fails as a timeout.
  A fake server's handler that waits with `setTimeout` waits on the fake clock.

One app timer reads a clock `fakeClock` leaves real: an alert dialog's confirming button ignores a mouse or touch press within a double-click (`doubleClickTime`) of the dialog opening, by `performance.now`.
A test gets past it with `pressInDialog("Discard")` (`src/test/dialog.ts`), which waits for the button named exactly that in the open alert dialog, focuses it, and presses Enter: a keyboard press counts at once.
The guard's own tests (`src/components/ui/alert-dialog.browser.test.tsx`) set `performance.now` themselves.

### Where tests live

The tests of the whole app, in `src`: `entry-paths` (the addresses the server links), `session-end` (a session that ends on an open page), `guards` (the route table's guards), `signed-out-pages` (what every signed-out page does), and `router` and `root` (the app router's options and the root route).

## Styling and components

How screens look, are laid out, and are worded (tokens, components, layout, patterns, wording) is in [DESIGN.md](DESIGN.md); read it before changing any screen.

Styling uses [Tailwind CSS](https://tailwindcss.com): utility classes in `className`, generated from `src/styles.css`.
`pnpm fix` sorts them in Tailwind's recommended order.
For class autocomplete, install the Tailwind CSS IntelliSense extension (VS Code: `bradlc.vscode-tailwindcss`).

UI components come from [shadcn/ui](https://ui.shadcn.com)'s React Aria flavour (`aria-nova` in `components.json`): each is a styled [React Aria Components](https://react-aria.adobe.com) part.
Its CLI copies each component's source into `src/components/ui`, where it becomes our code to edit; there is no component library to upgrade.
The theme (tokens, fonts, dark mode) is in `src/styles.css`.
From `web`, add a component with the pinned CLI, then format it:

```sh
pnpm exec shadcn add dialog
pnpm fix
```

Ours differ from the registry here:

- `checkbox`, `radio-group`: built on React Aria's `CheckboxField`/`CheckboxButton` (and the Radio pair), which replace the deprecated `Checkbox` and `Radio`.
  The label is the component's children.
  `switch`, built the same way, left with its last caller (Registration's old switch); its first new caller restores it from the file's history (`git log -- web/src/components/ui/switch.tsx`).
- `alert-dialog`: one `AlertDialog` holds the overlay and the dialog (no `AlertDialogContent`); `AlertDialogDescription` is React Aria's description slot, so the dialog is described by it; Cancel takes focus.
- `table`, `native-select`, `input-otp`: plain HTML (the registry's `table` is React Aria's interactive grid, wrong for read-only rows).
- The shell's components, in short:
  - `sidebar`: one left sidebar that collapses to a rail; the window's layout (`useLayout`), not CSS breakpoints, picks sidebar, rail, or drawer; in the rail layout the rail expands into the drawer, over the content; its owner stores the open state (no cookie).
    `Sidebar` is a named `nav`, its menus are lists, `SidebarInset` is a `div`.
    No variants, `SidebarRail`, or `sm`/`lg` sizes.
    `useSidebar()` gives the app `rail`, `isDrawer`, and `dismiss()`, which closes the drawer.
    The drawer also closes when the window's layout moves it, and a layout change that takes away the focused part, e.g. the open drawer or the top bar's button, gives focus to the sidebar's button shown now.
  - `sheet`: DESIGN.md's dialog look and timing; a side sheet's width comes from `--sheet-width`.
  - `popover`: holds a dialog, so it can mix links, buttons, and a toggle group, which a menu can't.
    `toggle-group`: a segmented control (the theme choice); every item needs an `id`; its keys are React Aria's toolbar keys (the group is one Tab stop, and arrows move between items without choosing), though a one-of-several group is announced as radios.
    React Aria's `RadioGroup` has the radio keys but takes no tooltips, which icon-only items need.
  - `tooltip`: the trigger is a React Aria button or link as is.
    It shows after the pointer rests 500 ms, then the next ones at once (React Aria's warm-up), and at once on keyboard focus.
    A tooltip holds no words found nowhere else: inside a dialog or drawer, assistive technology never reads it.
    Its `aria-describedby` repeats an icon button's name, which is React Aria's doing.
  - `skeleton` does not pulse.
    `spinner` is decoration.
- `dropdown-menu`: React Aria's `Menu` in a `Popover`; its items are 44 px on a touch screen (`pointer-coarse:min-h-11`), and it opens below its trigger, at its start, unless `placement` says otherwise.
- `grid-list` is ours: the message list, React Aria's `GridList` in its `Virtualizer`, rows of one height, type-to-find off.
  `GridListItem` takes `current` for the open row (`aria-current`, which React Aria passes on only through its `render` prop), whose open surface stays under the pointer; `GridListEnd` is the line under the last row.
- `avatar`: as the registry's; the conversation row rings it in the account colour.
  `empty`: words only.
- `toast` is ours: the registry offers only `sonner` (see DESIGN.md).
  It shows failures only; an action's Undo is `features/mail/conversations/undo.tsx`'s `UndoBar`, docked under the mail panes, which `showUndo` fills and `closeUndo` empties: a landmark F6 reaches (React Aria's `useLandmark`, from `react-aria`), whose Undo also runs on Ctrl or Cmd+Z, by `isShortcut` (`src/lib/shortcut.ts`), the check the sidebar's Ctrl+B shares.
  While toasts show, `--toast-space` holds the height they take, which a scrolling box uses as `scroll-pb-(--toast-space)`, so focus never lands under a toast (the list and the reading pane do); `showError` shows a failure until the member closes it, and not again while it shows; `closeToasts` closes all, e.g. on sign-out.
- No `drawer`: shadcn's `drawer` is a swipeable panel, usually from the bottom, and the React Aria registry's still builds it on Base UI, a second component library.
  The sidebar's drawer is shadcn's `sheet`, a side panel on React Aria's `ModalOverlay`.
  React Aria's own `Sheet` (1.22) adds swiping, but is new.
- Enter and exit animations use DESIGN.md's easing; with reduced motion, `src/styles.css` keeps their fades and drops their movement.

A form's `SubmitButton` gets `isPending` while its form sends, and disables the form's other submit buttons; `ReadError`'s Try again uses `isDisabled` while it reads again.

`AlertDialogAction`, the confirming button of a dialog that asks first, ignores a mouse or touch press that starts within 500 ms of the dialog opening: a dialog can open with that button under the pointer, and the second click of a double-click would confirm what the member never read.
Enter and Space still confirm at once.
With `closes="by-caller"` it leaves closing to the page: `ConfirmDialog` (`src/components/confirm-dialog.tsx`) keeps the dialog open while its request runs, with Cancel and Escape waiting, closes it on success, and shows a failure inside it, where pressing again retries.
When the change removed the button that opened the dialog, `fallbackFocus` says where focus goes.
Its children follow the description, e.g. a delete's list of what else it takes.

The theme is light, dark, or the system's, kept per browser in `localStorage` by `src/lib/theme.ts`; `useTheme` from `src/hooks` reads and changes it, as the member menu does.
`applyTheme` sets every duration to zero while it switches the colours and makes the browser restyle the page at once, so nothing fades from one theme to the other; zero, not `none`, because React Aria removes a closing tooltip only when its exit animation finishes.
A script in the root route's head marks the page dark before the first paint; the shell's Content-Security-Policy allows it by hash.

Data tables use [TanStack Table](https://tanstack.com/table), which supplies the rows and columns while shadcn's `Table` components render them.

Imports starting with `@/` point into `src`, e.g. `@/components/ui/button` is `src/components/ui/button.tsx`.

## API client

The browser calls Go through a client generated from the committed OpenAPI document.
After changing `api/generated/openapi.json`, regenerate the client from `web`, then check it:

```sh
pnpm generate
pnpm check
```

`pnpm generate` rewrites `src/api/generated`.
`amplop.ts` holds one function per operation, named by its operation ID, except operations tagged `Redirects`: another site sends the browser there, e.g. Google's return after its consent page, and a call from the app would use up what they carry.
`orval.config.ts` leaves them out but keeps every schema, e.g. `ConnectOutcome`, the outcome Google's return lands on the `/connected-accounts` page with.
It also leaves out every operation whose success answers something other than JSON, e.g. a message body for a frame or an attachment: the browser loads those itself from the URLs a JSON answer gives, and transport reads only JSON.
`model` holds each type as a [Zod](https://zod.dev) schema, which checks a value while the app runs.
`getHealth()` returns the success body, e.g. `{ data: { status: "ok" } }`.
If a contract change breaks code that uses the client, e.g. a renamed field, `pnpm check` reports it there.

## Errors

A failed call throws `ApiError`.
Its `kind` is `network` for communication or body-read failures, `timeout` when a local waiting limit expires, `http` for an error response, or `response` for a complete successful reply that breaks the expected contract.
Deliberate cancellation keeps its original error; a timeout remains a visible failure.

`status` holds the actual HTTP status whenever received.
Optional `problem` holds received Problem Details; HTML, unreadable bodies, and local failures never produce a stand-in problem.
Optional `requestId` holds the received `X-Request-ID`.
Optional `retryAfter` holds the received `Retry-After` header, even if reading the body fails.
A problem's own status can differ from the actual HTTP status; request decisions use `ApiError.status`.
`method` holds the request method so screens can distinguish a failed write from a failed read even when no response arrived.

Every generated function uses `src/api/transport.ts`, which checks success bodies against generated schemas and logs contract mismatches to the browser console.
For bodyless operations, Orval omits the schema; transport accepts only HTTP 204 and returns `undefined`.
JSON operations still require their promised body, so an unexpected 204 is a contract mismatch.
Error responses keep the same `ApiError` handling for both kinds of operation.

Error bodies with media type `application/problem+json` use `src/api/received-problem.ts`: members can be omitted, invalid members are ignored, and URI references can be relative or absolute.
Extra fields are dropped, not rejected.

The API's `detail` and input `message` are safe user text.
`userMessage(err)` from `src/api/problem.ts` shows the detail, then the title if no detail exists, and local fallback text if neither is usable.
A 429 adds when to try again, from its `Retry-After` and the response's `receivedAt`, as a local clock time rounded up to the minute: "Try again after 14:32.", or "Try again after 14:32 on Tuesday." on another day.
Without a usable header, or for a wait over six days, it says "Try again later.".
Unfamiliar problem types still show their safe text.
Tell apart failures that share a status by their problem type, compared with a constant typed `ProblemType`, e.g. `const setupDoneType: ProblemType = "/api/v0/problems/setup-done"`, so a type the contract drops fails the type check.

For writes, a missing response or HTTP 5xx cannot confirm whether the change took effect.
The message keeps any safe server explanation and asks the user to check before submitting again; ending signed-in browsers, changing a member, and disconnecting an account reload their list for that check.
Elsewhere, an unreadable success response says the server reported success but its result could not be loaded.
A received 4xx rejection keeps its normal explanation.
Failed submissions keep the form's values; the request reference remains available when received, except under a refusal the fields show in full (see Forms).

In `src/api/problem.ts`, `uncertainOutcome(err)` says whether a write's outcome is unknown; a read's never is, so a failed query never asks for a check.
`problemExplanation(err)` returns the detail-else-title text, and `uncertainMessage(err, advice)` puts that text before the feature's advice, e.g. "Check the list before trying again."

Zod's messages are developer text: `src/zod-config.ts` replaces them app-wide with `src/api/validation.ts`, which states the field's rule, e.g. "Enter a whole number from 1 to 10.".

## Reading data

Components call the API through generated [TanStack Query](https://tanstack.com/query) hooks, e.g. `useGetHealth()`.
Query sends the request, caches the result, tracks loading and errors, and by default refetches when the browser tab regains focus; five reads turn that off.
`src/api/retry.ts` supplies Query's retry defaults through `src/router.tsx`; transport sends each attempt once.
`src/api/retry-after.ts` handles header parsing separately from retry policy.

Reads retry connection failures, interrupted successful bodies, and actual HTTP 408, 429, 502, 503, or 504.
They stop after two retries.
A received rejection such as 422 still prevents retry if reading its body fails.
HTTP 500, local timeouts, complete replies that break the success contract, and deliberately canceled reads do not retry.
HTTP 408 and 504 responses are separate from a local timeout and remain eligible for retries.
The default applies to reads.
A write's retry comes from its operation, in `src/api/write-options.ts`: one the contract marks `x-idempotent`, e.g. Send Message with its `Idempotency-Key`, retries the same failures with the same waits as a read, each attempt with the same payload and key, if any; any other write is sent once.

Writes use `networkMode: "always"`: Query attempts them even when its browser connectivity indicator says offline.
That indicator can be wrong about whether a self-hosted API is reachable.
A failed write reports its communication failure instead of waiting for reconnection.
Reconnecting never submits it again; another attempt, beyond an idempotent write's own retries, requires the user to submit.
The form keeps entered values after a failed attempt.

Normal retry waits are 1 and 2 seconds.
On 429 and 503, a usable `Retry-After` can extend that wait, using integer seconds or an HTTP date.
Invalid or absent headers use normal backoff.
Each wait may take at most 5 seconds; a longer server delay stops retries instead of being shortened.
Scheduled waiting totals at most 10 seconds.
Request execution and offline pauses are outside that waiting limit.
Canceling an obsolete query also prevents its pending retries.
Go answers a request that ran out of its time with 503 `service-busy` and a `Retry-After` from its own timeout; when that wait is longer than a retry may take, the read shows its error and retry action at once.

Each HTTP attempt has a 15-second timeout covering sending and response body reading, leaving room around Go's 10-second work limit.
Received status and headers survive a body-read timeout.
The transport clears its timer when the attempt settles.
A timeout is recorded as `kind: "timeout"` and stops the read's retry sequence, even if headers already supplied an otherwise retryable status.
Repeating the same limit does not help a consistently slow response.
Reads with no response show "The request took too long. Try again."; deliberately canceled requests keep their original behavior.

Query owns retries for eligible failures; each new attempt has a fresh timeout.
The timeout does not bound the complete read operation: earlier attempts, retry waits, and offline pauses are separate.
Later refetches on focus or reconnection are separate operations too.
A timeout ends a write's submission, an idempotent write's retries included, and leaves the form's values available with the uncertain-outcome message above.

Mail is the exception: its lists read conversations through a [TanStack DB](https://tanstack.com/db) collection over the generated client (`features/mail/conversations/mail-data.ts`), pinned to 1.0.0-rc.1.4 and patched (`patches/`, see the NOTE in `pnpm-workspace.yaml`), with `@tanstack/query-db-collection` under it, so every list shares one copy of each conversation.
A list is a live query that loads 50 rows at a time as it scrolls; `mail-data.ts` turns each load into the API's pages, and re-reads only each open list's newest page: every 30 s while the tab shows, when it shows again, and back online (`refreshMail`).
The sidebar's unread counts are a second collection over List Places, read whole and again with those pages, so a count changes with the rows it counts; it shares List Places' query with the place route's loader, so a page reads them once (TanStack DB's `select` takes the list out of the answer).
The connected accounts, whose sync status the sidebar words, are read then too.
Check for new mail (`features/mail/conversations/check-mail.tsx`) asks the server to sync each account the list shows whose `allowedActions` include `sync`, then reads all three every 2 s for 30 s.
When a page fails, TanStack DB asks for the whole place to repair the list; `mail-data.ts` refuses that (hundreds of requests for a large Inbox), so the list keeps its rows, stops loading, and offers Try again, which replaces the conversations collection with an empty one (`restartMail`); the counts stay.
The rules that keep that cheap are in [DESIGN.md](DESIGN.md#data-for-mail).
The collections live per query client and end with the member's session (`onAccountDataClear` in `api/account-data.ts`), as do the router's loaded pages.
`clearAccountData` tells the browser's other amplop tabs over a `BroadcastChannel`, and a signed-in frame that hears it loads again, so a tab never shows one member's mail beside another's.
Mail actions, e.g. the row's star or the picking bar's Archive, go through `perform` (`features/mail/conversations/perform.ts`), which gives the picking bar's every action an Undo (`from: "picked"`), leaves feedback about a conversation to the latest action that changed the same thing on it (its place, read state, or star), sends several conversations in requests of at most the contract's limit, one after another (`runAction`'s `after`), and runs `runAction` (`features/mail/conversations/actions.ts`) instead of a mutation hook: it changes the rows and their unread counts at once, sends the action, and keeps the rows and counts the API answers with; a conversation the API refuses, or every one when the request fails, goes back as it was, and `perform` says why, in one toast for many, whose details (`showError`'s `details`) list them by reason; a later answer that changed again what failed on every conversation a toast names closes it (`closeAbout`): a toast is about keys of a conversation and what failed on it, e.g. `<id> place <label>`; Archive's and `unarchive`'s (Move to Inbox of an archived conversation) key is `<id> place inbox`, as they change the Inbox alone, and the other named actions', `untrash` (Move to Inbox from Trash) among them, is `<id> place`, which covers each place under it (`covers`).
Each action, an Undo included, takes its turn in one order as its requests are queued: it is the latest for its own keys and the earlier keys they cover, so an older action's late failure is said only while nothing later changed the same thing: after Archive then Move to, or Move to then Delete, the first one's failure stays unsaid, while a label added after Archive leaves "Couldn't archive" to be said.
A success closes only failures an older action said (`closeOlder`), each by its exact key, so a long action's late second request never closes a newer failure on a conversation its first request already changed.
Actions in flight at once keep none of their answers' counts, which each hold the whole of List Places at their own moment; the last to settle reads them again.
The reading pane reads its row from the same collection by ID, loaded from Get Conversation when no list holds it, so an action anywhere shows there at once; a failed read of it keeps the row as last confirmed, without an action's guess, and only a 404 lets it go.
Opening an unread conversation runs `read`.
A search's results (`features/mail/conversations/search.ts`, `search-results.tsx`) are a TanStack Query infinite read of Search Conversations, 50 a page, whose conversations join the same collection as a load of their IDs (`idsOf`), which takes the rows the search just read (`holdFound`) rather than asking again; so an action, Mark read included, shows on a result at once and every list agrees, and the rows leave with the results, as the reading pane's do.
The search keeps no cache once its page closes (`gcTime: 0`): a search opened again reads again, rather than show rows from before an action.
The package ships agent guides for its installed version in `node_modules/@tanstack/db/skills`.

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
