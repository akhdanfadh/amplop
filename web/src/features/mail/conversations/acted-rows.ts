import { useMemo, useSyncExternalStore } from "react";
import type { Conversation, Conversations } from "./mail-data";
import type { Place } from "./places";
import { inList } from "./rules";

/**
 * useActedRows returns loaded, the rows of place the list's query gave, with
 * what actions made of them since: each row as conversations has it now, without
 * those that left the place, and with those that left this list and came back.
 * complete says that the place has no rows after loaded. With no row left, each
 * change of conversations draws the list again, so it can ask them, as it is
 * drawn, whether mail waits that loaded does not have yet.
 *
 * NOTE: loaded alone can be old. After a refresh that changed a list's first
 * page, TanStack DB reads the loaded rows again and gives the list no change
 * until that read is answered, so an action pressed meanwhile would show late.
 * This hook can go once a list no longer waits so, e.g. with another paging
 * (https://github.com/akhdanfadh/amplop/issues/3).
 *
 * DESIGN: loaded says which rows there are, not conversations, which has gaps
 * until that read is answered: the newest page alone was read, and new mail
 * pushes its last rows out. So new mail waits for the list's query.
 */
export function useActedRows(
  loaded: readonly Conversation[],
  {
    complete,
    conversations,
    place,
  }: { complete: boolean; conversations: Conversations; place: Place },
): readonly Conversation[] {
  const store = useMemo(() => actedRows(conversations, place), [conversations, place]);
  return useSyncExternalStore(store.watch, () => store.read(loaded, complete));
}

/**
 * actedRows returns the rows useActedRows gives, as a store React reads. read
 * returns the same array until one of its rows changes, so a change elsewhere,
 * e.g. in a page not shown yet, draws nothing; with no row left, each change
 * gives a new one.
 */
function actedRows(conversations: Conversations, place: Place) {
  const inPlace = (row: Conversation) => inList(row, [place], undefined);
  let rows: readonly Conversation[] = [];
  // What rows was made from; undefined once conversations changed.
  let from: { loaded: readonly Conversation[]; complete: boolean } | undefined;
  // Each row that changed, as the server last gave it: one an action took out of
  // the place stays out when conversations drops it, and one whose action was
  // refused is back though conversations dropped it meanwhile.
  const changed = new Map<string, Conversation>();
  // The rows an action took out of this list, by ID, as the list last had them.
  const left = new Map<string, Conversation>();
  // Each row with a new date, by that row, as it stands in its old place.
  const inOldPlace = new WeakMap<Conversation, Conversation>();
  // now returns row, one the list has or had, as conversations has it, at the
  // date the list has it by: by its new one it would stand over new mail the
  // list doesn't have yet, and the list would take that mail for seen.
  const now = (row: Conversation) => {
    const current = conversations.get(row.id) ?? changed.get(row.id) ?? row;
    if (current.dateMs === row.dateMs) return current;
    const kept = inOldPlace.get(current);
    if (kept?.dateMs === row.dateMs) return kept;
    const moved = { ...current, date: row.date, dateMs: row.dateMs };
    inOldPlace.set(current, moved);
    return moved;
  };
  return {
    read: (loaded: readonly Conversation[], complete: boolean) => {
      if (from?.loaded === loaded && from.complete === complete) return rows;
      from = { loaded, complete };
      const ids = new Set(loaded.map((row) => row.id));
      const last = loaded.at(-1);
      const back = [...left.values()]
        .filter((row) => !ids.has(row.id) && conversations.has(row.id))
        // One older than every row of loaded: only where none can be missing
        // between.
        .filter((row) => complete || (last !== undefined && byNewest(row, last) < 0));
      const next = [...loaded, ...back]
        .map((row) => now(row))
        .filter(inPlace)
        // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
        .sort(byNewest);
      // An empty one is always new: the list then asks whether new mail waits.
      if (
        next.length === 0 ||
        next.length !== rows.length ||
        next.some((row, i) => row !== rows[i])
      )
        rows = next;
      return rows;
    },
    watch: (tell: () => void) => {
      // What changed before the list listened.
      from = undefined;
      const watch = conversations.subscribeChanges((events) => {
        from = undefined;
        for (const { value } of events) {
          // Not an action's guess, which a refusal takes back without a word.
          if (!value.$hasPendingWrites) changed.set(value.id, value);
          const shown = inPlace(value) ? undefined : rows.find((row) => row.id === value.id);
          if (shown) left.set(value.id, shown);
        }
        tell();
      });
      return () => watch.unsubscribe();
    },
  };
}

/**
 * byNewest compares two conversations by a list's order, as its query sorts
 * them: newest first, then by ID, the highest first.
 */
function byNewest(a: Conversation, b: Conversation): number {
  if (a.dateMs !== b.dateMs) return b.dateMs - a.dateMs;
  if (a.id === b.id) return 0;
  return a.id < b.id ? 1 : -1;
}
