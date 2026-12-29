import { createTransaction, type Transaction } from "@tanstack/db";
import { placeKey, type Conversation, type Conversations, type PlaceCounts } from "./mail-data";
import { countChanges, guess, guessedFields, idsOf, type Request } from "./rules";

/**
 * Guesses is what every list and unread count shows of requests amplop has not
 * answered yet, over the rows and counts as amplop last sent them. show shows
 * the guesses of requests, in their order, in place of those it showed before,
 * and keeps mail's collections loaded until clear, which takes every guess off
 * and lets them go.
 */
export type Guesses = {
  show: (requests: readonly Request[]) => void;
  clear: () => void;
};

/**
 * createGuesses returns the Guesses of one member's conversations and
 * placeCounts, showing none.
 *
 * DESIGN: all guesses are one transaction that is never committed: it is
 * rolled back and drawn again from the requests left as one leaves, so no
 * guess outlives its own request. One persisting transaction for each request
 * would leave a refused one's fields on screen while a later one on the row
 * waits, since TanStack DB lays the later guess's whole row, and would hold
 * back every row read meanwhile.
 *
 * NOTE: it rests on what TanStack DB does and does not promise. Check each
 * after an upgrade (1.0.0-rc.1.4): a pending transaction holds back no read; a
 * rollback and a new draw in one tick draw nothing in between; a new
 * subscription reports a row's first change as an insert; and a pending
 * transaction does not keep its collections from the cleanup timer, so show
 * subscribes to both. A second optimistic writer on these collections would
 * have its rollback take these guesses with it. The list rests on one more:
 * isLoadingSubset (useLoading).
 */
export function createGuesses({
  conversations,
  placeCounts,
}: {
  conversations: Conversations;
  placeCounts: PlaceCounts;
}): Guesses {
  let shown: readonly Request[] = [];
  let drawn: Transaction | undefined;
  // The conversations with a guess in drawn.
  const guessed = new Set<string>();
  // The collection drops a row once no list holds it, e.g. as the member opens
  // another place, but the sidebar still counts it. So its counts are guessed
  // from these two.
  //
  // Each guessed conversation's row without its guesses, as the collection had
  // it at the last draw that found it there. So one changed elsewhere since can
  // be counted one off, until its own request is answered.
  const lastConfirmed = new Map<string, Conversation>();
  // Each one no list holds, as the guesses in drawn leave it, for the next guess
  // on it.
  const unlisted = new Map<string, Conversation>();
  let letGo: (() => void) | undefined;

  /**
   * drawGuess changes the rows and the unread counts as request's guess has
   * them, inside the transaction that runs it.
   */
  const drawGuess = (request: Request) => {
    const rows: Conversation[] = [];
    const after = new Map<string, Conversation>();
    const by = new Map<string, number>();
    for (const id of idsOf(request)) {
      const confirmed = conversations.base.get(id);
      if (confirmed) lastConfirmed.set(id, confirmed);
      const listed = conversations.get(id);
      const row = listed ?? unlisted.get(id) ?? lastConfirmed.get(id);
      if (!row) continue;
      const guessedRow = guess(row, request);
      after.set(id, guessedRow);
      if (listed) {
        rows.push(row);
        guessed.add(id);
      } else unlisted.set(id, guessedRow);
      for (const change of countChanges(row, guessedRow)) {
        const key = placeKey(change.accountId, change.place);
        by.set(key, (by.get(key) ?? 0) + change.by);
      }
    }
    if (rows.length > 0) {
      conversations.update(
        rows.map((row) => row.id),
        (drafts) => {
          for (const draft of drafts) {
            const row = after.get(draft.id);
            if (row) Object.assign(draft, guessedFields(draft, row));
          }
        },
      );
    }
    const places = [...by].filter(([key]) => placeCounts.has(key));
    if (places.length === 0) return;
    placeCounts.update(
      places.map(([key]) => key),
      (drafts) => {
        for (const draft of drafts) {
          const n = by.get(placeKey(draft.accountId, draft.place)) ?? 0;
          draft.unread = Math.max(0, draft.unread + n);
        }
      },
    );
  };
  const draw = (requests: readonly Request[]) => {
    if (requests.length === 0) return;
    drawn ??= createTransaction({ autoCommit: false, mutationFn: () => Promise.resolve() });
    drawn.mutate(() => {
      for (const request of requests) drawGuess(request);
    });
  };
  const redraw = () => {
    // A row just answered may have no guess left, and can go before an Undo
    // names it again.
    for (const id of lastConfirmed.keys()) {
      const confirmed = conversations.base.get(id);
      if (confirmed) lastConfirmed.set(id, confirmed);
    }
    const before = drawn;
    drawn = undefined;
    guessed.clear();
    unlisted.clear();
    before?.rollback();
    draw(shown);
  };
  const keepLoaded = () => {
    const rows = conversations.subscribeChanges((events) => {
      const named = new Set(shown.flatMap((request) => idsOf(request)));
      // A row that comes back, e.g. with a list opened again, has lost its
      // guess. One with a guess is left alone: the guess itself can be what is
      // reported as an insert.
      const lacksGuess = events.some(
        ({ type, key }) => type === "insert" && named.has(String(key)) && !guessed.has(String(key)),
      );
      // Once every subscriber has the row: drawn now, the others would hear the
      // guess before the row it is on, and a list would show the row for good.
      if (lacksGuess) queueMicrotask(redraw);
    });
    const counts = placeCounts.subscribeChanges(() => undefined);
    return () => {
      rows.unsubscribe();
      counts.unsubscribe();
    };
  };

  return {
    show: (requests) => {
      letGo ??= keepLoaded();
      const before = shown;
      shown = requests;
      // Requests that only joined the end are drawn over the rest, so a press
      // costs its own rows, not those of every one that waits.
      if (before.every((request, i) => request === requests[i]))
        draw(requests.slice(before.length));
      else redraw();
    },
    clear: () => {
      shown = [];
      redraw();
      lastConfirmed.clear();
      letGo?.();
      letGo = undefined;
    },
  };
}
