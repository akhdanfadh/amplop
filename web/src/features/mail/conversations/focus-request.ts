import { useCallback, useEffect, useSyncExternalStore } from "react";
import { onAccountDataClear } from "@/api/account-data";
import type { Place } from "./places";

/**
 * FocusRequest is a row an action took out of view or brought back, e.g. one
 * in the reading pane that sent the member back to its list: the list focuses
 * that row itself when it stays, e.g. after Mark unread, or is back, else the
 * row that took its place, by where this one sat in the list's order.
 */
export type FocusRequest = { id: string; dateMs: number; stays: boolean };

/**
 * The open request, by its list's key.
 */
const requests = new Map<string, FocusRequest>();
const listeners = new Set<() => void>();

function emit(): void {
  for (const listener of listeners) listener();
}

// One member's requests end with their session (onAccountDataClear), so the
// next member's list never moves focus by them.
// The module lives as long as the page, so it never stops listening.
void onAccountDataClear(() => {
  requests.clear();
  emit();
});

/**
 * listKey returns the key of place's list, of account alone when given.
 */
export function listKey(place: Place, account: number | undefined): string {
  return `${place} ${account ?? ""}`;
}

/**
 * requestRowFocus asks key's list to focus row, or the row that takes its
 * place.
 */
export function requestRowFocus(key: string, row: FocusRequest): void {
  requests.set(key, row);
  emit();
}

/**
 * takeRowFocus ends key's request, once its list has carried it out.
 */
function takeRowFocus(key: string): void {
  if (requests.delete(key)) emit();
}

/**
 * useRowFocusRequest returns the open request for key's list, if any.
 */
function useRowFocusRequest(key: string): FocusRequest | undefined {
  return useSyncExternalStore(
    (changed) => {
      listeners.add(changed);
      return () => listeners.delete(changed);
    },
    () => requests.get(key),
  );
}

/**
 * AskedRow is the row a list is asked to focus, by its ID, and what to run
 * once it has, as GridList takes them.
 */
export type AskedRow = { askedRow: string | undefined; onAskedRow: () => void };

/**
 * useAskedRow returns the row key's list is asked to focus, by its ID, as
 * GridList takes it: what rowFor finds for the open request, once the
 * list's rows have loaded. A request that no row answers ends, as does one
 * still open when the list goes.
 */
export function useAskedRow({
  key,
  loaded,
  rowFor,
}: {
  key: string;
  loaded: boolean;
  rowFor: (request: FocusRequest) => string | undefined;
}): AskedRow {
  const open = useRowFocusRequest(key);
  const request = loaded ? open : undefined;
  const askedRow = request && rowFor(request);
  const onAskedRow = useCallback(() => takeRowFocus(key), [key]);
  // A request ends with its list, too: one opened hidden on a phone, from a link,
  // has drawn no row to carry it out, and opened again later, it starts at its top.
  useEffect(() => onAskedRow, [onAskedRow]);
  const unanswered = request !== undefined && askedRow === undefined;
  useEffect(() => {
    if (unanswered) onAskedRow();
  }, [unanswered, onAskedRow]);
  return { askedRow, onAskedRow };
}

/**
 * nextRow returns the index in rows, newest first then by ID descending,
 * of the row request asks to focus: its own while it stays and is listed;
 * else the next older, else the one above; undefined when no other row is
 * left. A leaving row may still be among rows, before its guess reaches
 * the list.
 */
export function nextRow(
  rows: readonly { id: string; dateMs: number }[],
  request: FocusRequest,
): number | undefined {
  if (request.stays) {
    const own = rows.findIndex((row) => row.id === request.id);
    if (own !== -1) return own;
  }
  const older = rows.findIndex(
    (row) => row.dateMs < request.dateMs || (row.dateMs === request.dateMs && row.id < request.id),
  );
  if (older !== -1) return older;
  let above = rows.length - 1;
  if (rows[above]?.id === request.id) above--;
  return above >= 0 ? above : undefined;
}

/**
 * nextResult is nextRow for a search, whose results have an order of their
 * own: the ID of the result request asks to focus: its own while it stays
 * among shown; else the one after it in order, which still holds a result
 * an action took out, else the one before; undefined with none left. For a
 * conversation the search doesn't hold, it is the first result.
 */
export function nextResult(
  order: readonly string[],
  shown: ReadonlySet<string>,
  request: FocusRequest,
): string | undefined {
  if (request.stays && shown.has(request.id)) return request.id;
  const at = order.indexOf(request.id);
  const after = order.slice(at + 1).find((id) => shown.has(id));
  if (after !== undefined) return after;
  for (let n = at - 1; n >= 0; n--) if (shown.has(order[n])) return order[n];
  return undefined;
}
