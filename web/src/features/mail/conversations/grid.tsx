import { useMemo, useRef, type FocusEvent, type ReactElement } from "react";
import { useRouter } from "@tanstack/react-router";
import { Collection } from "react-aria-components";
import { useListConnectedAccounts } from "@/api/generated/amplop";
import type { ListedAccountOutput } from "@/api/generated/model/listedAccount.zod";
import type { SearchMatchOutput } from "@/api/generated/model/searchMatch.zod";
import type { Retrying } from "@/api/read-failure";
import { useKeptSignedOut } from "@/api/session-end";
import { RetryButton } from "@/components/retry-button";
import { GridList, GridListEnd, GridListLoadMore } from "@/components/ui/grid-list";
import { Spinner } from "@/components/ui/spinner";
import { useFocusHome } from "@/lib/focus-home";
import { offeredIn, useAct, type ReaderList } from "./act";
import type { ActionMail } from "./actions";
import { useToday } from "./dates";
import type { AskedRow } from "./focus-request";
import { RowLabelsContext, rowLabelsOf, useLabels } from "./labels";
import { useKeepPlace, useRestIntent, useRowSize } from "./list-state";
import type { Conversation } from "./mail-data";
import { usePickingGrid, type Picking } from "./picking";
import { isViewPlace, type AppHref } from "./places";
import { ConversationRow, PickingContext } from "./row";
import { changersOf } from "./rules";

/**
 * Older is what stands after a list's rows, each with its words: more to
 * load, which load asks for as the member scrolls near it; the list's end;
 * more to load, but no connection to load it by; or a page that failed to
 * load, with Try again.
 */
export type Older =
  | { state: "more"; says: string; loading: boolean; load: () => void }
  | { state: "end"; says: string }
  | { state: "offline"; says: string }
  | { state: "failed"; says: string; retrying: Retrying; retry: () => void };

/**
 * ConversationGrid draws rows, the conversations of list, as one grid named
 * name, and acts on them: each row's star and actions, on mail; opening one
 * at hrefOf's address, read ahead as the pointer or focus rests on it; and
 * picking. matches holds, for a search, each result's message that matched
 * best, by conversation ID: beside the rows and not in them, since a row
 * that is a new object is built again, and one star would build every
 * result. openId is the conversation the reading pane shows; asked is the
 * row the list is asked to focus (useAskedRow); older is what stands after
 * the rows. The first row on screen stays where it is as rows above it
 * change; another list's rows, e.g. a new search's, take a new key: they start
 * at their top, and a row keeps the hrefOf, list, and mail it was built with, so
 * a change of those alone does not reach it. onScroll hears how far down it is
 * scrolled, in pixels.
 *
 * DESIGN: whoever draws it has rows to show, or older ones to wait for: what a
 * list shows while it has neither (loading, empty, failed) and what stands
 * above its rows are its own.
 */
export function ConversationGrid({
  name,
  mail,
  list,
  rows,
  matches,
  hrefOf,
  openId,
  picking,
  asked,
  older,
  onScroll,
}: {
  name: string;
  mail: ActionMail;
  list: ReaderList;
  rows: readonly Conversation[];
  matches?: ReadonlyMap<string, SearchMatchOutput>;
  hrefOf: (row: Conversation) => AppHref;
  openId: string | undefined;
  picking: Picking;
  asked: AskedRow;
  older: Older;
  onScroll?: (top: number) => void;
}): ReactElement {
  const router = useRouter();
  const { places, account } = list;
  const accounts = useListConnectedAccounts().data?.data.accounts;
  const accountsById = useMemo(
    () => new Map<number, ListedAccountOutput>(accounts?.map((a) => [a.id, a])),
    [accounts],
  );
  // The accounts whose conversations take actions, as the API says.
  const changers = useMemo(() => changersOf(accounts), [accounts]);
  const ringed = account === undefined && (accounts?.length ?? 0) > 1;
  // The labels rows mark, the list's own label left out.
  const labels = useLabels();
  const leaveOut = places.length === 1 && !isViewPlace(places[0]) ? places[0] : undefined;
  const rowLabels = useMemo(() => ({ labels: rowLabelsOf(labels), leaveOut }), [labels, leaveOut]);
  const now = useToday();
  const { size: rowSize, probe } = useRowSize();
  const keepPlace = useKeepPlace(rows, rowSize);
  // A row's action runs as the reading pane's toolbar runs it, the open
  // row's too.
  const { act } = useAct(mail, list, openId);
  const hrefById = (id: string) => {
    const row = rows.find((r) => r.id === id);
    return row && hrefOf(row);
  };
  const pickingGrid = usePickingGrid({ picking, rows, hrefOf: hrefById });
  const readAhead = useRestIntent((id) => {
    const href = hrefById(id);
    if (href) void router.preloadRoute(href);
  });
  // Focus resting on a row reads its conversation ahead, as hovering does.
  const onFocus = (event: FocusEvent) => {
    const row =
      event.target instanceof Element ? event.target.closest("[data-conversation]") : null;
    const id = row?.getAttribute("data-conversation");
    if (id) readAhead.rest(id);
  };
  // A page kept signed out to copy from (watchSessionEnd): its banner says
  // why nothing loads, and Try again can't work until the member signs in again.
  const keptSignedOut = useKeptSignedOut();
  // Try again goes once its page has loaded, also with nobody pressing: the
  // row just above it takes focus, so the list stays where the member reads.
  // The list itself would put it on its own last row in focus, or its first.
  const box = useRef<HTMLDivElement>(null);
  const failed = useRef<HTMLDivElement>(null);
  useFocusHome(failed, () => (box.current ? lastRowInSight(box.current) : null));

  return (
    <div
      ref={box}
      className="flex min-h-0 flex-1 flex-col"
      onFocus={onFocus}
      onFocusCapture={keepPlace.onFocusCapture}
      onBlur={readAhead.leave}
      {...pickingGrid.boxProps}
    >
      {/* 1 rem square, so the rows follow the browser's text size. */}
      <span
        ref={probe}
        aria-hidden="true"
        className="pointer-events-none invisible absolute size-4"
      />
      <RowLabelsContext value={rowLabels}>
        <PickingContext value={pickingGrid.anyPicked}>
          <GridList
            ref={keepPlace.ref}
            aria-label={name}
            rowSize={rowSize}
            currentRow={openId}
            {...asked}
            {...pickingGrid.gridProps}
            onScroll={({ currentTarget }) => onScroll?.(currentTarget.scrollTop)}
            className="min-h-0 flex-1"
          >
            {/* Not hrefOf, which is new at each draw: every row loaded would be
                built again each time. */}
            <Collection items={rows} dependencies={[now, accountsById, ringed, changers, matches]}>
              {(row) => (
                <ConversationRow
                  conversation={row}
                  match={matches?.get(row.id)}
                  account={accountsById.get(row.accountId)}
                  ringed={ringed}
                  // Outside the Inbox, e.g. in All mail, the chip tells a
                  // conversation still there from an archived one, as
                  // Gmail's list does.
                  markInbox={!(places.length === 1 && places[0] === "inbox")}
                  href={hrefOf(row)}
                  now={now}
                  // React Aria's links never preload: the router reads the
                  // conversation ahead, as its own Link would.
                  onRest={() => readAhead.rest(row.id)}
                  onLeave={readAhead.leave}
                  list={offeredIn(places)}
                  changers={changers}
                  onAction={(action) => act(row, action)}
                />
              )}
            </Collection>
            {older.state === "more" && (
              <GridListLoadMore
                isLoading={older.loading}
                onLoadMore={() => {
                  if (!older.loading) older.load();
                }}
                className="justify-center"
              >
                <Spinner />
                <span className="sr-only">{older.says}</span>
              </GridListLoadMore>
            )}
            {(older.state === "end" || older.state === "offline") && (
              <GridListEnd>{older.says}</GridListEnd>
            )}
          </GridList>
        </PickingContext>
      </RowLabelsContext>
      {/* After a failed page, scrolling loads nothing more. */}
      {older.state === "failed" && !keptSignedOut && (
        <div ref={failed} role="alert" className="@container border-t">
          {/* Under 17.5rem, e.g. a phone's width with large text, the button
              stands under the words, and so at the left, as a SettingsRow's
              does. */}
          <div className="flex flex-wrap items-center gap-3 px-4 py-2 text-sm">
            <p className="flex-1 basis-full @[17.5rem]:basis-0">{older.says}</p>
            <RetryButton
              size="sm"
              besideText
              retrying={older.retrying}
              onRetry={older.retry}
              className="justify-items-start @[17.5rem]:justify-items-end"
            />
          </div>
        </div>
      )}
    </div>
  );
}

/**
 * lastRowInSight returns the lowest of the grid's conversations in box that
 * ends inside it: one that shows whole, or, in a box too low for a whole one,
 * one cut at its top or just above the box, which keeps the list near its place.
 * It returns null while there is none.
 *
 * DESIGN: it goes by where the rows stand, not by their order in the page:
 * until a scroll has ended, the Virtualizer leaves the rows it drew for it
 * last in the page, those above the others too. It asks for conversations,
 * not for any row: what stands after them, the list's end or more to load, is
 * a row too, and takes no focus.
 */
function lastRowInSight(box: HTMLElement): HTMLElement | null {
  const end = box.getBoundingClientRect().bottom;
  let last: HTMLElement | null = null;
  let lowest = Number.NEGATIVE_INFINITY;
  for (const row of box.querySelectorAll<HTMLElement>("[data-conversation]")) {
    const { top, bottom } = row.getBoundingClientRect();
    if (top < lowest || bottom > end) continue;
    last = row;
    lowest = top;
  }
  return last;
}
