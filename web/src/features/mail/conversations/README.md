# Mail conversations

The mail sidebar, its places and lists, search, labels, actions and the reading pane's conversation, in one flat folder.

## The parts

Every source file is under one part.

- **Sidebar and places.** The mail sidebar, the places it lists, a place's address and page.
  `nav.tsx`, `account-status.ts`, `folds.ts`, `overflow.ts`, `places.ts`, `address.ts`, `place-page.tsx`, `panes.tsx`, `check-mail.tsx`
- **List and rows.** One place's conversations, the grid they share with a search's results, and how a row shows one.
  `list.tsx`, `grid.tsx`, `list-state.ts`, `acted-rows.ts`, `row.tsx`, `people.ts`, `dates.ts`, `sender-avatar.tsx`, `focus-request.ts`
- **Picking.** Choosing several rows and the bar that acts on them.
  `picking.ts`, `picking-bar.tsx`
- **Actions and undo.** What an action may do and which conversations a place holds, an action's guess and how the lists show it, sending each in its turn, and taking it back.
  `rules.ts`, `actions.ts`, `guesses.ts`, `perform.ts`, `act.ts`, `slots.ts`, `undo.tsx`
- **Search.** The box, the filters, and the results in a list's place.
  `search.ts`, `search-box.tsx`, `search-filters.tsx`, `search-dates.tsx`, `search-results.tsx`, `marks.tsx`
- **Labels.** The member's labels and every way to move, label, make, edit or delete.
  `labels.ts`, `label-menu.tsx`, `label-chips.tsx`, `label-dialog.tsx`, `label-actions.tsx`, `label-gone.tsx`
- **Reader.** The open conversation in the reading pane, and its toolbar.
  `reader.tsx`, `toolbar.tsx`
- **Data.** Mail's collections and the counts read from them.
  Mail lists, the reading pane, and mail actions read and write TanStack DB collections over the generated client functions; a message's content is read through its generated Query hook, in `useMessageContent`.
  The rules the collections follow are in the comments of `createConversations`, `loadOne`, `viewFlags`, `ConversationList`, `useActedRows`, `runAction`, and `createGuesses`.
  A paged list's live query joins no other collection; it looks account details up instead.
  `mail-data.ts`, `place-counts.ts`
- **Words.** What the folder says to a member.
  `text.ts`, `words.ts`

A new file joins its part, and a deleted one leaves it, in the commit that does it.
From this folder, this prints every file the list misses:

```sh
for f in *; do [ -f "$f" ] || continue; case $f in *.test.*|README.md) continue;; esac; sed '/^## An action/q' README.md | grep -qF "\`$f\`" || echo "$f"; done
```

## An action

[The mail action walk](../../../../README.md#a-mail-action-archive-from-a-row) follows Archive from a row to every list.
What it leaves out, e.g. the Undo, a refusal, or going back from the reading pane, is in the comments of `perform` and `useAct`.

## What `change-mail` switches off

Every file that offers a mail action or a label task leaves out the accounts without `change-mail`.
`toolbar.tsx`, `picking-bar.tsx`, `row.tsx`, `grid.tsx`, and `reader.tsx` take `Changers`, and `reader.tsx` also marks read on open only for them; `label-menu.tsx` and `label-chips.tsx` are handed the answer; `nav.tsx` reads each account's `allowedActions` itself.

## Known limits

A conversation changed elsewhere, below the first page of a list, keeps its old state there until the member opens it or reloads the page.
Ends with the change feed.

On a touch screen, a sidebar name cut short stays cut, e.g. a label three levels deep in the drawer: touch has no hover or focus to show it whole.
The page it opens names it again, with more room: a label in its heading, an account in the list's header.
Reopened when a member on a phone can't tell two labels apart.

A screen reader on a touch screen has no announced way to start picking rows, as no row has a menu.
Reopened by a member who uses a screen reader on a touch screen.

At 200% text, a search's filter sentence fills most of a short list pane before the first result: it stays above the results, whose own box scrolls.
Reopened by a member who meets it.

A search match past where a result's subject or snippet is cut short shows only once the row is opened, as in Gmail's list.
Reopened by a member who misses a result for it.

A mail action pressed while amplop starts or updates shows its change for a moment before the refusal puts it back.
Reopened by a member who took the moment for a change that was made.

A change pressed a moment before an iPhone closes the tab can be lost, as it closes one without asking.
Reopened by a member who lost some.
