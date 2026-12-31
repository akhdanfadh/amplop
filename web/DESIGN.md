# amplop web design

The rules for how amplop's web app looks, is laid out, and talks.
Read this before changing any screen, component, or interface text.
This file is what to do; the reasons sit beside the rules that need one.

## Principles

- **Calm chrome, colour for accounts.** Navigation, buttons, and surfaces are neutral grey.
  The one chrome colour is the primary blue, for what the member can act on.
  Account colours are the only other colour in the chrome, and they mean "which account"; a status's tone and a search match are the rest.
- **Colour never alone.** An account is a colour and its name.
  A status is a colour, an icon, and a word.
  Unread is weight and a bar at the row's edge, with read rows a step quieter; never a colour alone.
- **Only what exists.** A button, menu item, or link appears only when its action is built.
  No placeholders that do nothing.
- **Words, not decoration.** Empty and error states explain the cause and the next step in words; no illustrations, glows, gradients, or emoji.
- **First-party first.** shadcn's React Aria flavour, React Aria, and TanStack libraries before anything hand-built; documented API before workarounds.
  When a workaround is unavoidable, a comment beside it says why.

## Tokens

Tokens are the CSS variables in `src/styles.css`, mapped for Tailwind in `@theme inline` ([shadcn theming](https://ui.shadcn.com/docs/theming)).
Components use token classes (`bg-primary`, `text-muted-foreground`), never raw colours, e.g. `bg-[#fff]`.
A colour outside a class, e.g. in a `style`, an SVG's `fill` or `stroke`, or a CSS rule, is a token's variable too, e.g. `var(--primary)`.

### Colour

Every pair meets WCAG 2.2 level AA: 4.5:1 for text, 3:1 for a mark that carries meaning.
`src/styles.browser.test.tsx` computes each pair of tokens in its list, in both themes, and fails below that.
Any other fill mixed in a component is checked by hand.
A new pair joins that test's list before it is used; never assume a grey pair passes.
The values are in `src/styles.css`.

| Token                                                           | Use                                                                                                                                  |
| --------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `background`                                                    | Page and panes (mild, never pure white or black)                                                                                     |
| `foreground`                                                    | Body text                                                                                                                            |
| `sidebar`, `muted`, `secondary`                                 | The sidebar, and any surface a step off the page                                                                                     |
| `card`, `popover`                                               | Raised surfaces, menus                                                                                                               |
| `sheet`                                                         | The message body's sheet, white in both themes                                                                                       |
| `muted-foreground`                                              | Secondary text, meta, snippets                                                                                                       |
| `read-foreground`                                               | A read row's sender and subject, a step quieter than an unread row's `foreground`                                                    |
| `border`                                                        | Hairlines; decoration only                                                                                                           |
| `input`                                                         | Field outlines, and an outlined button's                                                                                             |
| `accent`                                                        | Hover surface (shadcn's name; not a brand colour); an item of a menu or a select takes see-through `foreground` instead              |
| `primary`, `primary-foreground`                                 | Primary buttons, links                                                                                                               |
| `primary-hover`                                                 | A hovered primary button                                                                                                             |
| `logo-ink`                                                      | The logo's letters, the logo only                                                                                                    |
| `selection`                                                     | The open row, the current nav item, the chosen theme, and the flash on a message a link opened                                       |
| `destructive`, `success`, `warning`, `info`                     | A status's text and icons, alone or on its own tint                                                                                  |
| `destructive-tint`, `success-tint`, `warning-tint`, `info-tint` | Behind a status's text and icons                                                                                                     |
| `destructive-tint-hover`                                        | A destructive button under the pointer, and a destructive menu item in focus                                                         |
| `highlight`                                                     | Search matches; text on it uses `foreground`                                                                                         |
| `ring`                                                          | The focus ring                                                                                                                       |
| `qr`                                                            | The QR code's frame                                                                                                                  |
| `account-1` to `account-8`                                      | An account's colour, which the server hands out and stores with the account (`Color` in `../backend/internal/mail/connectedaccount`) |

Account colours 1 to 4 stay distinct under protanopia, deuteranopia, and tritanopia; 5 to 8 are distinct for typical vision only.
No account colour is blue, red, or pure green, so an account never reads as a link or a status.

### Type

IBM Plex Sans Variable (`@fontsource-variable/ibm-plex-sans`), one family, bundled with the app.
Its `I`, `l`, and `1` have shapes of their own, which sender addresses need; its `0` is only narrower than its `O`.

| Use                                                                    | Class                          | Weight                                                        |
| ---------------------------------------------------------------------- | ------------------------------ | ------------------------------------------------------------- |
| Meta: dates, counts                                                    | `text-xs`                      | regular                                                       |
| Snippets, secondary text                                               | `text-snippet`                 | regular                                                       |
| Interface body: rows, nav, forms, buttons, settings leads and sections | `text-sm`                      | regular; `font-medium` for buttons, nav, and a picker's title |
| Unread sender and subject                                              | `text-sm`                      | `font-semibold`, `dark:font-[650]`                            |
| Plain-text message body                                                | `text-message`                 | regular                                                       |
| Settings section headings                                              | the page's base size, no class | `font-semibold`                                               |
| Pane and dialog titles                                                 | `text-lg`                      | `font-semibold`                                               |
| Message subject in the reading pane                                    | `text-subject`                 | `font-semibold`                                               |
| Page titles                                                            | `text-2xl`                     | `font-semibold`                                               |

Sentence case everywhere; no uppercase or letter-spaced labels; no negative letter spacing below 16 px; `tabular-nums` on every number that lines up.

A date or time a member reads goes through `src/lib/datetime.ts`, or, in mail, `src/features/mail/conversations/dates.ts`, so every screen writes them alike, and in a `SettingsList` `When` draws one the server gave; `retryAdvice` alone names a weekday with a formatter of its own.

### Space, size, shape, motion

- **Spacing:** Tailwind's 4 px steps.
  Inside a control 8-14 px; rows in a nav or menu 2 px apart; related fields 8-12 px; groups 24-32 px; pane and page edges 24 px desktop, 16 px phone.
  Equal things get equal sizes; no one-off values such as `mt-[13px]`.
- **Control height:** 36 px for a fine pointer, 44 px for a coarse one (`pointer-coarse:`), set in the components themselves, never per page.
  A control inside a list row is 24 px, as `StarButton` is, and says why.
  Nav rows 32 px (44 px coarse); a list row is `rowHeight`.
  Buttons in dense bars (the sidebar's header, a toast, a drawer's close) 32 px (44 px coarse), so they sit level with the nav rows beside them.
- **Radius:** controls `rounded-lg`, menu items `rounded-md`, menus, cards and the message sheet `rounded-xl`, dialogs `rounded-2xl`, each a step of `--radius` in `src/styles.css`.
  Pills only for status badges, a list row's marks, and recipient chips.
- **Elevation:** no shadow on page, panes, list, or sheet.
  A menu, a popover, or a toast takes `shadow-popover` and a hairline, since it shares the card's surface and may lie over a card.
  A dialog takes `shadow-dialog` over the page dimmed by `scrim`; the drawer dims it the same way.
- **Motion:** one easing, `ease-standard`; hover and press take `--default-transition-duration` (`src/styles.css`), menus, tooltips, and a toast's fade in 200 ms, dialogs and sheets 250 ms.
  Animate colour, background, border, opacity, and transform only (`transition-colors`, never `transition-all`).
  A layer over the page that opens or closes with `animate-in` or `animate-out` names its transitions beside the duration, `transition-none` when it has none: a duration alone gives every property a transition.
  Reduced motion turns movement into fades.
  Nothing loops except a spinner while work is actually running.
- **Focus:** every control shows a ring, `focus-ring`, or `focus-ring-inset` where that one would be cut or cross a neighbour, both in `src/styles.css`; what only code focuses, e.g. a heading, shows the same ring when the keyboard put focus there, and as a page opens only after a key.
  One exception: the message editor's text fields, which have no box, show only the caret, and the editor card's border turns `input` while focus is inside it; its chips, buttons, and From keep the ring for the keyboard.
  When the control with focus goes, its region's home takes focus (`useFocusHome`).
  It scrolls into view only if that control was in sight: focus never moves what a member has scrolled on to read.
  When a menu or a dialog closes, focus goes back to what opened it, or, if that has gone, to the home around it, else to the page's home, without a scroll; after a refusal at a field of the form behind, it goes to that field.
  When the compose window closes, focus goes back to where the member last was in the page, since the docked window never blocks the page, or to the page's home if nothing there had focus.
  A control that is only disabled for a moment gets focus back once it is enabled.
  The page does not scroll as a control gets focus back, so an email read beside the compose window stays where it was.
  Two exceptions scroll the page to where focus goes back: the Undo bar as it goes (`UndoBar`), and the last toast as it closes, unless the pointer was used last, which is React Aria's doing (`Toaster`).
  A page picked in the sidebar or a menu takes the keyboard to its home: mail to its list, a settings page to its title (`useArrival`).
  Code focuses a text field only where typing is the next step, since on a phone that opens the keyboard over the page.
  A signed-out page, an error, and an open conversation or Outbox message take it to their title.
  The first load starts in the page too, with no ring: the next Tab goes to the page's first control.
  F6 into a page goes back to what last had focus there, or to the page's home when nothing did or it has gone.
  A step that continues what the member is typing focuses its one field instead, its instruction as the field's description: the sign-in code, so a code typed at once lands.
  No skip link: a skip button (a `#` link would change the address) is the next step if testing shows a need.
- **Cursor:** the hand only over links, which take the member somewhere else; buttons, list rows, and every other control keep the arrow, as in desktop apps (Tailwind 4's default for buttons).
  One exception, as in Gmail: a message's header, whose empty space folds the message, shows the hand.
- **Links:** `textLinkClass`; `lineLinkClass` for a link on a line of its own; `smallLinkClass` for one in small text beside a label.
  An action inside a line of muted text that stays on the page, e.g. the reading pane's "In reply to", is a muted link: a button drawn as a link (`Button variant="link"`) in `muted-foreground`, underlined, with the arrow cursor of a button.

## Components

shadcn/ui's **React Aria flavour** for every component.
Icons are `lucide-react`, 16 px, in the text colour of their role.

| Need                                     | Component                                                                                   |
| ---------------------------------------- | ------------------------------------------------------------------------------------------- |
| Sidebar, rail, drawer                    | `sidebar`, its drawer a `sheet`                                                             |
| List beside the reading pane             | none: the list has a fluid width ("Layout")                                                 |
| Member menu with the theme choice        | `popover` holding a `toggle-group`                                                          |
| More menus                               | `dropdown-menu`                                                                             |
| Icon button names, and shortcuts         | `tooltip`, but none on an in-row toggle whose icon and state are its meaning, e.g. the star |
| Error toasts                             | `Toaster`, on React Aria's Toast                                                            |
| An action's Undo                         | the Undo bar, `UndoBar`                                                                     |
| From picker in compose and reply         | `select` (shows the account mark)                                                           |
| Recipient chips                          | React Aria's `TagGroup` in the field                                                        |
| Search box                               | `input-group` holding a search input; no dropdown                                           |
| A day, and a range of days               | `calendar` (month and year menus), React Aria's `DateField` for typed days                  |
| Placeholder rows, spinners, empty states | `skeleton`, `spinner`, `empty`                                                              |
| Status                                   | `badge` with tones neutral, info, success, warning, destructive                             |
| Initials avatars                         | `avatar`, plus the account ring                                                             |
| Confirmations                            | `alert-dialog`                                                                              |
| A short form over the page               | `dialog`, e.g. New label                                                                    |

## Layout

Four layouts by window width; `Layout` in `src/hooks/use-layout.ts` names each and where it starts.
A wide window shows the sidebar, the list, and the reading pane side by side; a phone shows one at a time.
The list has a fluid width and no divider to drag.

A signed-in page scrolls in its own box, so the top bar and the banners above it stay in view.
Where they leave that box too little room, e.g. many banners in a low window, all of it scrolls together, and the box keeps a least height that grows with the text (`Frame`).

The URL holds where the member is, never passing state (picked rows, unsent text, the compose window).

On a settings page every section has its heading at the left and its values, forms, or list at the right, and a section's state stands with its values, e.g. "On" as a badge.
A form that needs the width, e.g. a step with a QR code, takes the whole page while it is open (`SettingsSection`).
The heading and the sentence under it stay in sight while their section scrolls: beside it, or, on a phone, at the top, unless large text or a low window leaves too little room.
A list there (`SettingsList`) scrolls with the page, never in a box of its own, so only one thing scrolls.

Where scrolled content is cut, its edge says that there is more:

| Where                                                                                          | Edge                                                                      |
| ---------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| amplop's own content under a bar or a heading that stays, on a settings page                   | a line and a short fade, while something is under it (`barEdgeClass`)     |
| a scrolling box with nothing drawn at its edge, e.g. the sidebar, or a settings page's own top | a fade alone (`edge-fade-y`, `SettingsPage`)                              |
| an open email under its toolbar                                                                | a line alone: an email brings its own colours, on which a fade is a smear |

## Patterns

### Forms

- "(optional)" marks optional fields (`optional` on the field); required ones are unmarked.
- A one-time code is a `CodeField`.
- A number that names something, e.g. a port, is a `TextField` with a number keyboard; `type="number"` is for amounts, since its arrow keys and wheel change the value.
- A value that is not the member's own, e.g. a mail server's username and password, asks password managers to stay out (`ignoredByManagers`), which not every manager obeys.
  Reopened if a manager fills the member's amplop sign-in into those fields.
- The form kit shows errors and holds a server's refusal (`useAppForm`, `useFormRequest`).
  A request failure shows through `RequestError` (a reference only for faults): under the button, or just above the bar of buttons that ends a dialog or the compose window.
  Success shows as what the save leads to: the settings view again, with its badge and a note under it (`ResultLine`) naming any next step ("Settings saved. Send a test message to check them."), or an outcome screen; no form stays open to say "Saved".
- A 429 says when to try again as a clock time (`retryAdvice`), and a limit under a minute in words (`syncNotice`).
  Accepted: a wait under a minute reads as the next minute (only machine-speed bursts reach the flood guard, counted per client address), and the text never turns into "You can try again now" (the limits people meet, under-a-minute ones aside, run 10 minutes or more).
  Reopened if a limit people meet gets a window under a few minutes.
- A page warns before leaving (`LeaveWarning`) only when leaving loses what can't be redone in moments.
  The tab also asks as it closes while a mail change is not sent yet (`sendAll`), since it would be lost without a word.
  The compose window comes along between pages, so it asks only as it closes, as the page unloads, as it leaves for sign-in, and on a phone as its history entry is left.
  Sign-in, the code forms, setup, and the pages emailed links open don't warn: what they hold is quick to type again, and an emailed link still works from the email.
  Cancel on a form opened in place discards without asking: its name says so, and what it drops is settings, quick to enter again.
  Discard on a reply asks first when it would drop typed text, as leaving would: a reply is a long text.
- One independent choice applies at once, e.g. the theme, or is saved at once where a later step carries it out, e.g. what happens to passwords when maintenance ends; related fields save together with Save.
  Choices that each need a line of their own are `RadioChoice`s, so what each does stands on the page.

### Buttons

- **Place:** where the eye is when it gets to them.
  Under text or fields, they stand at the left, where the text starts, the main one first, e.g. "Save and send test", "Save only", "Cancel".
  Beside text, e.g. at the end of a list's row, they stand at the right.
  Where the row is too narrow, they move under the text, and so to the left.
  At the end of a dialog or a picker, they stand at the right, the main one last.
  On a phone a dialog stacks them over its full width, the main one on top.
- **Width:** as wide as its words, but for the main button on a signed-out card and those under it, and the buttons on a whole-page state's card, which are as wide as the card; the words wrap where their line is too short, e.g. on a phone with large text, and it grows when it is pressed and says what runs.
  A button beside it may step aside; text and other rows stay where they are, so there its place keeps the room (`KeptPlace`).
- **Colour:** a button that opens a question is outlined, unless it is the way on, e.g. Open registration, which is blue.
  It is red where the answer destroys something saved, e.g. Disconnect, or where its opposite stands in the same list, e.g. Deactivate beside Reactivate.

### Outcome screens

When a signed-out page's form gives way to a result, e.g. "Check your email", "This link no longer works", or "This sign-in has ended" on the code step, the result becomes the page (`SignedOutPage`), in the same card as the form pages and, like them, without an icon: the title says the outcome.

- The title says what happened and takes focus, so a screen reader reads the outcome first.
  A short lead or paragraph says why and what next.
- The ways on are `OutcomeLinks`.
  A button that only brings the form back, e.g. "Ask again or change the address" under "Check your email", stays outlined even alone: the way on is the inbox.
  A failed check's "Try again" is its way on, so primary.
  A link out of the flow, e.g. "Back to sign in", stays under the card.
- Showing the form again, e.g. "Ask again or change the address", keeps what was typed and puts focus in the field.

### Feedback

- **Asking first:** a change with no Undo asks first when it loses something the member can't get back, when it changes what somebody else can do, or when one press acts on many things at once.
  So signing out one browser does not ask, and signing out all others does.
  Send again on a message that might have been sent asks for a reason of its own: it might arrive twice.
  A form that says above its button what else changes does not ask again, unless it needs the account's password (below).
  It asks in an `AlertDialog`: the title asks, the body states the consequence and what is kept, the buttons name the actions ("Disconnect Studio"), focus starts on the safe one.
  A change the server must confirm holds in its dialog until the server answers (`ConfirmDialog`).
  Close registration, Disconnect on Connected accounts, a sidebar label's Delete, Sign out of all other browsers, cancelling two-factor setup, and Sign out's question about unsent work do this; Send again closes at once and reports on the page, until it holds its change in the dialog too.
  A question answers itself only where waiting does harm: a Sign out that still waits for mail's changes goes after `answerMs`, counted down in its words, since the member may have walked away from a shared computer.
  After a lost answer, Sign out of all other browsers and cancelling two-factor setup hold it until a read tells what came of it.
  A change that needs the member's password, e.g. a save of System email, asks for it in the question, which is then a `Dialog` (`PasswordDialog`): it says why, focus starts in the password field, since typing is the next step, a wrong password shows at the field, and its button names the action in the pressed one's words.
  As in an `AlertDialog`, no press by pointer counts until the question has shown for a moment (`HoldUntilSeen`), and nothing is sent, because a browser can fill the password by itself.
  A change of two-factor authentication that already asks for a code or a password, e.g. turning it off, confirms with it on the page instead: the red button opens the field, the consequence sits above it, the submit is red (`SubmitButton variant="destructive"`), and a way back keeps things as they are.
  Two-factor setup asks for the password on the page too, as its first step (`PasswordStep`).
- **A failed action** rolls back and shows an error toast that stays until dismissed, with the fix: a reconnect sends the member to Connected accounts.
- **Toasts:** form results stay inline.
  Nothing important lives only in a toast.
- **Banners** for conditions that last (`Banner`) sit at the top of the content of every signed-in page, stacked as `Frame` orders them: an ended session while the page keeps work to copy, offline, amplop starting or updating, syncing stopped on this amplop, maintenance, restored from a backup, for an administrator system email changed, then each setup step the member owes.
  The member's own conditions come first: offline, nobody can know of an update.
  Maintenance tells an administrator who can use amplop and leads to the page that ends it, and tells a member, whom it keeps out, that the tab goes on afterwards; that one has no link.
  Each banner follows one fact from the server and none waits for another: what a step can't do yet, e.g. a verification link while nothing is saved, the server refuses and says why.
  Two are exceptions: a member's maintenance banner gives way while amplop updates, and the one about a restore waits until the maintenance that restore started has ended, whose own banner leads to the same page.
  A setup banner stays on every page until its step is done, the one for maintenance until it ends, the one about a restore until the member dismisses it, and the one for a change of system email until the time the server gives.
  On the page its link leads to, each keeps its sentence and drops the link.
  The one about a restore is dismissed on that page, under all there is to check, and Security then keeps a link to the page, so one press hides no warning for good.
  The banner for a change of system email has no way to dismiss it, because whoever is in the account could use it.
  The setup banners sit in a "Setup reminders" landmark: they come before where the keyboard starts, so a screen reader finds them there.
  For the same reason signed out, offline, updating, syncing stopped, maintenance, restored from a backup, and system email changed are each a landmark of their own ("Signed out", "Offline", "Updating", "Mail sync stopped", "Maintenance", "Restored from a backup", "System email changed") while they show, and announced when they appear on an open page.
  The system email step reflects the last test, not whether mail sent since arrives: the server records only tests.
  Ends when the server records failed sends and the step follows them.
  Signed-out pages show only offline and updating.
  A limit one section has reached, e.g. a full list of signed-in browsers, is said in that section, in a neutral `NoticeBox`.
- **The answer to a press** in a section or a row is a line with an icon, under what was pressed: `ResultLine`, or `RequestError` when the request failed.
  A result that takes the pressed button's place, e.g. "Signed out" in a browser's row (`SessionList`), stands there without that line.
  A section whose button is gone for good can answer in its heading, e.g. "Maintenance has ended" (`EndSection`) or "Notice dismissed" (`DismissSection`), which then takes focus.
  On a page kept after the session ended, a press that would ask for the password moves focus to the banner's link to sign in instead (`PasswordDialog`).
  A request that worked and brings bad news, e.g. a test message the mail server refused, is a `ResultLine` too.
  Green says that a change is now in effect, so a sent link, which has verified nothing yet, is neutral.
  A message that stands on its own, e.g. a page's notice, is a `NoticeBox`.

### States

- **Loading:** a slow load keeps the page before it, then shows the router's pending view (`pendingAfterMs`, `pendingAtLeastMs`); the first load, with no page before it, shows that sooner (`firstLoadHiddenMs`), as does sign-in after a Sign out or an ended session, whose page has gone (`openSignIn`).
  While amplop starts or updates, a view that waits with no layout around it, and so no banner above, is the updating card (`UpdatingPage`) in place of "Loading...".
  A member whom maintenance keeps out as the app loads meets a card like it, with Sign out (`MaintenanceCard`); one who is at work keeps their page, under the banner.
  Inside a page, the first load of something whose shape is known, e.g. a list or a section, shows a `Skeleton` that holds its room, and of anything else a spinner with words (`LoadingLine`): a shape that turns out wrong would move the page all the same.
  Both show only after a moment (`pending-delay`), so a quick load shows nothing.
  A `LoadingLine` that also tells something new shows at once (`isNews`).
  Background re-reads show nothing.
- **Empty:** words only, the cause and one next step: "Connect your first account" with Connect Gmail, or, with no Google client, "Gmail can't be connected yet" with a next step for whoever reads it (a member asks their administrator; an administrator adds the client); "Nothing in Inbox", also under an account filter, whose header already names the account; "Nothing in Projects", a label by its own name, its parents in the header; "Studio is still syncing. Its mail appears here as it is copied."; "No spam"; "Trash is empty".
- **Failure:** what failed, that nothing was lost, Try again, a reference for faults.
  In a page the failure stays until Try again is answered, its button saying "Trying again...", or, while the read waits for the connection, "Tries again when you're back online." as plain text in the button's place; only a whole page that failed gives way to "Loading...".
  A mail list with a page that failed, its first or an older one, also tries again by itself after the next read of a list that works, and does not show that it tries; a search's results wait for Try again.
  A message's body tries again by itself once, and once more when amplop is ready after an update.
  A failed refresh keeps what the page shows and says why, above the sections of a settings page (`RefreshError`), or e.g. in a line above a mail list ("Couldn't refresh. amplop isn't answering; showing mail from 10:42.").
  What nobody can know after it gives way: on Security, "No other browsers are signed in." to the button that signs them out (`SessionList`).
  A failed older page keeps the rows shown and stops loading, with "Couldn't load older conversations." and Try again under the list.
- **A whole-page state** with neither the app's frame nor the signed-out layout around it, e.g. a first load that failed, is a card under the logo, as on the signed-out pages (`StatePage`, `UpdatingPage`, `MaintenanceCard`).
  Its logo is no link.

### Status badges

A status shows with `StatusBadge`, or `StatusWord` in a line with no room for a pill, in the tone (`Tone`) of what it asks of the member:

| Tone        | Used for                                                                                                            |
| ----------- | ------------------------------------------------------------------------------------------------------------------- |
| Neutral     | Waiting, Tried again, Dismissed, Not verified, Admin, You, Deactivated, This browser, Signed out, Open, Closed, Off |
| Info        | Sending, Syncing (spinner)                                                                                          |
| Success     | Sent, Verified, On, Two-factor on, Tested                                                                           |
| Warning     | Not confirmed, Needs reconnecting, Reconnect, Not set up, Paused, On (maintenance)                                  |
| Destructive | Not sent, Sync failed                                                                                               |

Deactivated, Open, and Closed are an admin's choice, not a fault, so neutral; Paused (registration opened, but system email untested) asks for a look.
On and Off stand beside the name of what they switch: two-factor authentication, where On is the good state, and Maintenance, where On keeps members out and so asks for a look, as Paused does; elsewhere the words name it, e.g. "Two-factor on" in the list of members.
Up to date shows only on the page whose job is that status (Connected accounts); elsewhere the usual state shows nothing.

## Wording

- Plain and exact, in the second person.
  "amplop" is lowercase, even at the start of a sentence.
- Sentence case.
  Buttons are a verb and what it acts on, and the verb carries into the result ("Archive", "Conversation archived").
  A button that opens and closes details is "Details": "Show details" is false once they are open.
  Gmail's own names win where members know them: "Not spam".
- Errors say what happened and what to do; no "Sorry", "Oops", or exclamation marks.
- Full sentences end with a period; labels, buttons, headings, and badges do not.
- No em dashes or curly quotes.
- Digits, with a comma for thousands ("2,140 messages", `countOf`, or `formatCount` for the number alone).
- A form field's placeholder shows a format ("name@example.com"), never instructions; a search or filter box's may name what it searches.
  A select with nothing chosen says what to choose ("Choose an account"): it holds no typed text, so the words go only once a choice takes their place.

| Use                       | Means                                                                                                    | Not              |
| ------------------------- | -------------------------------------------------------------------------------------------------------- | ---------------- |
| member                    | A person who signs in to amplop                                                                          | user, customer   |
| account                   | A connected mailbox (one Gmail address)                                                                  | mailbox, inbox   |
| member account            | What a person signs in to amplop with; "your account" to its owner; on signed-out pages, plain "account" | account          |
| this amplop               | The installation, in admin text                                                                          | instance, server |
| conversation              | One list row, a thread                                                                                   | thread           |
| message                   | One email in a conversation                                                                              | mail item        |
| label                     | A Gmail label                                                                                            | tag              |
| sync                      | Copying mail from the provider                                                                           | fetch, import    |
| Trash, Spam, Archive      | As Gmail names them                                                                                      | Bin, Junk        |
| two-factor authentication | Short: two-factor                                                                                        | 2FA, MFA, TOTP   |
| signed in, signed out     | Whether a browser is using a member's account                                                            | session          |

The server writes a problem's `detail`.
The app shows it, or words the problem's type itself; it never rewords a `detail`.

Three uses of other words are right: "server" for the operator's own machine or a mail server, "inbox" for a person's mail outside amplop ("Check your inbox"), and "account" for the one amplop signs in to a mail server with.

One way to say the same thing:

| What               | Form                                                                                                                                    |
| ------------------ | --------------------------------------------------------------------------------------------------------------------------------------- |
| Contractions       | Everywhere: "Couldn't", "Can't"                                                                                                         |
| The subject        | No "we" or "our": no subject, or "amplop" where the sentence needs one                                                                  |
| An unknown outcome | "Your password might not have been changed.", then the next step (`failureMessage`); "might", never "may", which can read as permission |
| A list             | "A, B, and C", with the comma before "and" (`names`)                                                                                    |
| Spelling           | British: "cancelled", "minimise"                                                                                                        |
| A page             | "in Connected accounts"                                                                                                                 |
| An ellipsis        | Three plain dots: "Saving..."                                                                                                           |

Words sit in the file that uses them.
A function that chooses or joins words by its input (a count, a list, a status, an error) lives in the feature's `text.ts` with a unit test, as does a message that two files must show alike; `text.ts` holds nothing else.
A function that only fills a name into a sentence chooses nothing: write the sentence where it is used.

## Known limits

What amplop accepts today on every screen, and what would reopen each.
A limit of one feature is in that feature's README.

- Until drafts are built, typed text lives only in the page's memory.
  A member on an iPhone can lose it with no warning (a reload, a closed tab, a tab the phone dropped), because iOS Safari lets no page ask before it leaves ([MDN, `beforeunload`](https://developer.mozilla.org/en-US/docs/Web/API/Window/beforeunload_event#browser_compatibility)).
  Ends when saved drafts are built.
- The words of a Sign out, a sign-in, or a Cancel setup that waits, e.g. "Signing out...", can stand for up to twice `requestTimeoutMs` when amplop is silent: the look at what came of it after a lost answer (`lookUpSession`, `signedInAs`, the browsers' list in `SessionList`, the status in `useSetupFlow`) waits as long again.
  The last two are tried again when the connection fails (`shouldRetry`), so they can stand longer on one that fails slowly.
  A Sign out pressed while the last step of a two-factor setup waits for its answer waits for that first (`cookieReplacingPaths`), so up to three times.
  One pressed while mail's changes wait for amplop (`beforeSignOut`) waits for those first: after `asksAfterMs` it asks, and `answerMs` later it goes unless the member stays.
  A window made narrower or wider than a phone's meanwhile closes that question, and the Sign out goes at the same time all the same.
  Reopened by a member who took any of them for a page that hangs.
- "Loading...", and the words of a sign-in that worked just before an update, can stand until amplop is ready, under the notice that says why (`README.md`, "While amplop starts or updates").
  Reopened by a member who took that for a page that hangs.
- Text a member starts after they pressed Sign out, while it waits to be sent or for its answer, goes without a question: the question covers what the page holds at the press.
  A mail change pressed then can be dropped.
  The member menu and the question block the page meanwhile, but Security's button and a toast's Try again do not, nor does the menu once Back or a resized window takes it away.
  Reopened by a member who lost text or a change that way.
- A Sign out that waits, or whose answer comes, after someone signed in again in the same browser signs them out too (`beforeSignOut` and `keepalive` in `useSignOut`).
  The newer session stays under "Signed-in browsers" until it expires, though nobody can use it.
  Reopened by a member who met it.
- A member who presses Sign out and closes the tab before the answer is signed out, but the browser's other tabs aren't told: a signed-in page on screen can show what it holds until it next asks amplop, a mail page at its next check for new mail (`newestEveryMs`), any other with the sidebar at the next check of the accounts (`idleRefresh`), and a page with unsent work stays, under the banner.
  The two-factor offer has no such check: it finds out at its next request.
  A Sign out that still waits for the last step of a two-factor setup (`cookieReplacingPaths`) has not been sent yet: closing the tab drops it, and the member might stay signed in.
  Nor has one that waits for mail's changes: the browser asks before it closes the tab, but not on an iPhone, and then the member stays signed in.
  A Sign out that waits because amplop is starting or updating has not been sent yet, or was refused: closing the tab leaves the member signed in.
  Reopened by a member who found their mail on screen after closing the tab.
- No tool checks keyboard reach, and no accessibility checker, e.g. axe, runs in a browser.
  Static lint rules run, and tests check the focus ring on the shared controls, the badges' contrast and the tokens' contrast.
  Reopened by a contrast or missing-name problem that reaches a member, or by a public claim of WCAG support.
- Nothing tells us when a colour, a spacing value, or a touch size changes by accident.
  That is caught by eye.
  Reopened when a member reports it.
- Icon buttons are named only by their tooltips, which a touch screen never shows, as in Gmail's app, e.g. the reading pane's toolbar, Check for new mail, the theme choice, the picking bar, and the compose window's buttons.
  Reopened by a member on a touch screen who can't tell what a button does.
- A screen reader hears no confirmation after some actions, e.g. a member deactivated, a registration setting saved or Check now finished, and not that new mail arrived or that a list is loading.
  WCAG 4.1.3 (Status Messages) is not met for them.
  Nobody checks the app with a screen reader.
  Reopened by a member who uses a screen reader, or by a public claim of WCAG support.
- A conversation's messages show at once that they load, not after a moment as "States" asks ([#51](https://github.com/akhdanfadh/amplop/issues/51)).
  Ends when they have a `LoadingLine`.
- The compose window and a reply say in plain words, and at once, that the accounts load, not as "States" asks ([#52](https://github.com/akhdanfadh/amplop/issues/52)).
  Ends when each follows it.
- A load that ends just after "Loading..." came up keeps it there for the rest of `pendingAtLeastMs`, longer than the load needed.
  On a phone, a place picked in the drawer that loads slowly leaves the page before it on the screen for up to `pendingAfterMs`, with no sign that the tap counted.
  Reopened by a member who took either for a page that hangs.
- In Chrome before 145 and Safari before 18.4, the first load starts at the top of the document, not in the page: those browsers would draw a ring there before any key (`arriveAt`).
  Reopened by a member of such a browser who has to Tab through the sidebar.
- After Enter in a field, a screen reader does not say that the form is sending: focus stays in the field, and only the button's words change.
  The new message window on a phone is the exception: focus moves to Send.
  Reopened when a member reports it.
- A spinner that turns for longer than 5 seconds beside other content can't be paused, which WCAG 2.2.2 (Pause, Stop, Hide) asks for.
  Reopened by a member it disturbs, or by a public claim of WCAG support.
- In Windows' contrast themes, marks made of a fill or a shadow vanish, e.g. the unread bar, the open item's bar and a popover's edge; text and borders stay.
  Nobody has checked the app in one.
  Reopened by a member who uses one.
- A toast covers the lower right of the reading pane, or of a docked compose window's text, until it closes.
  With details open, tall toasts can also cover most of that window's Minimise and Close, and the right half of its fields; Send and Discard stay clear.
  Reopened by a member who could not read or reach what a toast covered.
- On a phone, a toast covers most of the compose window's Discard until it closes.
  Reopened when a member reports it.
- On a phone, a toast covers most of the member menu's button in the open sidebar until it closes.
  Reopened when a member reports it.
- On a phone, a toast can sit behind the on-screen keyboard while a member types.
  On a simulated Android phone it stands above the keyboard in a reply, and behind it in the compose window until the page is scrolled ([#221](https://github.com/akhdanfadh/amplop/issues/221)).
- In a narrow window, a toast covers what ends a conversation, Reply or a reply's Discard, and most of a reply's message box, until it closes.
  At a list's end, toasts cover the last rows and what stands under them, e.g. Try again, until they close.
  For the keyboard the toasts step aside (`stepAside`), but not for a control taller than they are or than half the window, e.g. the message box.
  Reopened by a member who could not read what they typed, or reach what a toast covered.
- Toasts that step aside for the keyboard cover what is at the window's top, e.g. the list's toolbar, until focus moves on, and in a low window many of them do not all fit there: one is cut, and they scroll.
  They can also stay there after a click into a message that is under them and less tall than they are, or once the control they stepped aside for has gone.
  Reopened by a member who missed something there.
- On a touch screen, a toast drops as one below it closes by itself, also under a finger about to press it.
  Reopened by a member who pressed the wrong thing that way.
- A toast that fails as it draws closes by itself, and nothing tells the member that a message is missing.
  One whose code fails as the toast goes, e.g. in an effect's cleanup, still takes the page down.
  Reopened by a member who missed one that way.
- Buttons repeated per row, e.g. "Deactivate", share one name for a screen reader, which hears the row's name as their description only on Connected accounts, Members, and Security, and an address is read in parts, e.g. "ana @example.com".
  Reopened by a member who uses a screen reader.
- On a signed-out page (`SignedOutPage`) a long address may take one more line than its length needs, because it breaks before the "@", a dot, or a hyphen.
  Reopened when a member reports it.
- Quick presses on one spot act once, e.g. archiving row after row by clicking in place.
  With a mouse nothing more acts until a pause as long as the browser's double-click time, mostly the system's own.
  With a finger or a pen the next tap acts half a second after the last one that did, or at once when it lands 22 px or more away, so a double tap that drifts can star a message and unstar it.
  A press that hit nothing counts too, so a button ignores a quick press right after one just beside it.
  Reopened when a member reports it.
- Some controls answer quick presses on one spot in their own way.
  The calendar's month buttons take every press.
  With a mouse, a button that opens a menu or a list ignores a press within half a second of the one before, e.g. just after it closed its menu, or just after it came up under the pointer, and so does a row while Ctrl or Cmd is held.
  A row's hover buttons ignore the second of two quick clicks whose first closed a menu, though they are in view again by then.
  Reopened when a member reports it.
- A question in an `AlertDialog` or a `PasswordDialog` takes no press by mouse, finger, or pen made in the first half second it shows, and gives no sign that it ignored one.
  Focus stays where it was, so what is typed next still lands in the password field.
  In Safari on an iPhone the pause can end sooner, and a quick second tap can take focus from the field (`HoldUntilSeen`).
  An ignored press counts as a quick press all the same: with a mouse, clicks that go on after it act only after the pause above; with a finger or a pen, the next tap acts at the latest half a second after it.
  Escape works at once, and so does Enter on Cancel; an Enter pressed in that time sends no password.
  Reopened when a member reports it.
- A finger that moves too far for a press, e.g. in a swipe back, presses nothing, unless the browser itself takes it for a tap.
  On a row that can be picked it must also be down for less than half a second, so a long press that drifts picks nothing.
  A tap that drifts can be lost while the page is too busy to hear the browser's click in time, and a page blocked for that half second can still pick the row a finger swiped across.
  What the swipe began on still takes focus.
  Reopened when a member reports it.
- The shortcuts for the sidebar and Undo take only the modifier the app names: Cmd on a Mac, Ctrl elsewhere.
  So on a Mac, Ctrl+B and Ctrl+Z run neither.
  Reopened by a member who reports it.
