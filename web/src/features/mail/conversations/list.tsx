import {
  useEffect,
  useMemo,
  useState,
  type FocusEvent,
  type ReactElement,
  type UIEvent,
  useCallback,
  useEffectEvent,
  useSyncExternalStore,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import { linkOptions, useRouter } from "@tanstack/react-router";
import { useLiveInfiniteQuery } from "@tanstack/react-db";
import type { HealthNode } from "@tanstack/db";
import { Collection, Link } from "react-aria-components";
import { ArrowUpIcon } from "lucide-react";
import { useCountNewConversations, useListConnectedAccounts } from "@/api/generated/amplop";
import type { ListedAccountOutput } from "@/api/generated/model/listedAccount.zod";
import type { ReadFailure } from "@/api/read-failure";
import { ApiError } from "@/api/transport";
import { accountName } from "@/components/account-mark";
import { useOnline } from "@/hooks/use-online";
import { ReadError } from "@/components/read-error";
import { RetryButton } from "@/components/retry-button";
import { Button, buttonVariants } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyTitle } from "@/components/ui/empty";
import { GridList, GridListEnd, GridListLoadMore } from "@/components/ui/grid-list";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { useKeptSignedOut } from "@/api/session-end";
import { cn } from "@/lib/cn";
import {
  WholePlaceRefused,
  mailData,
  onListRead,
  refreshNewest,
  type Conversation,
} from "./mail-data";
import { useAct } from "./act";
import { useToday } from "./dates";
import { listKey, nextRow, useAskedRow } from "./focus-request";
import { useKeepPlace, useRestIntent, useRowSize } from "./list-state";
import { usePickingGrid, type Picking } from "./picking";
import { RowLabelsContext, rowLabelsOf, useLabels } from "./labels";
import { isViewPlace, type Place } from "./places";
import { ConversationRow, PickingContext, createOpenStore, type RowAccount } from "./row";
import { perform } from "./perform";
import { changersOf, placeWhere } from "./rules";
import {
  connectGmail,
  emptyTitle,
  listEnd,
  listFailed,
  listLoadingMore,
  listName,
  newConversations,
  showingNew,
  noAccountsText,
  olderFailedText,
  noAccountsTitle,
  refreshFailed,
  stillSyncing,
} from "./text";
import { clockTime } from "@/lib/datetime";

/**
 * Rows per page: the API's default page.
 */
const pageSize = 50;

/**
 * How often the "N new conversations" count is asked again, as often as
 * the list's newest page.
 */
const newCountEveryMs = 30_000;

/**
 * Placeholder rows while the first page loads: about a window's worth.
 */
const placeholderRows = 10;

/**
 * ConversationList is the list of a place's conversations, of account alone
 * when given: newest first, 50 at a time as the member scrolls; new mail
 * waits behind "N new conversations" while the member is scrolled down.
 * openId is the conversation the reading pane shows; placeName names the
 * place in an empty list's words. picking holds the picked rows; onRows
 * hears the rows shown and whether the list has reached its end.
 */
export function ConversationList({
  place,
  placeName,
  account,
  openId,
  picking,
  onRows,
}: {
  place: Place;
  placeName: string;
  account: number | undefined;
  openId: string | undefined;
  picking: Picking;
  onRows: (rows: readonly Conversation[], complete: boolean) => void;
}): ReactElement {
  const client = useQueryClient();
  const router = useRouter();
  // Taken once: after sign-out drops the member's mail, this list, still
  // drawn for a moment, must not start a new collection and read again.
  const [{ conversations, placeCounts }] = useState(() => mailData(client));
  const accounts = useListConnectedAccounts();
  const accountList = accounts.data?.data.accounts;
  const accountsById = useMemo(
    () => new Map<number, ListedAccountOutput>(accountList?.map((a) => [a.id, a])),
    [accountList],
  );
  // The accounts whose conversations take actions, as the API says.
  const changers = useMemo(() => changersOf(accountList), [accountList]);
  // The labels rows mark, a label's own list leaving it out.
  const labels = useLabels();
  const rowLabels = useMemo(
    () => ({ labels: rowLabelsOf(labels), leaveOut: isViewPlace(place) ? undefined : place }),
    [labels, place],
  );

  // One live query per list, with its own key; the collection's ID tells one
  // member's lists from the ones before.
  const list = useLiveInfiniteQuery(
    (q) =>
      q
        .from({ c: conversations })
        .where(({ c }) => placeWhere(c, place, account))
        .orderBy(({ c }) => c.dateMs, "desc")
        .orderBy(({ c }) => c.id, { direction: "desc", stringSort: "lexical" }),
    { pageSize, queryKey: ["mail-list", conversations.id, place, account ?? null] },
  );

  // The newest date shown while the member is scrolled down; newer rows
  // wait behind the "N new conversations" button. null shows them all.
  //
  // DESIGN: applied here, never in the query: as a date bound in the
  // query, TanStack DB reads the whole place each time it moves.
  const [anchor, setAnchor] = useState<number | null>(null);
  const rows = useMemo(
    () =>
      anchor === null || !list.data.some((row) => row.dateMs > anchor)
        ? list.data
        : list.data.filter((row) => row.dateMs <= anchor),
    [list.data, anchor],
  );
  const hidden = list.data.length - rows.length;
  const newest = list.data[0]?.dateMs;
  const loading = useLoading(list.collection);
  // Whether the place has rows after those loaded.
  //
  // NOTE: hasNextPage is false also while such rows are being read, e.g. once
  // an action took every row loaded, and after that read failed. The last
  // answer known then stands (more). One case is left: while Try again reads and
  // no loaded row is left, the page says that the place is empty, since the list
  // then says neither that it loads nor that it failed
  // (https://github.com/akhdanfadh/amplop/issues/51).
  const [more, setMore] = useState(list.hasNextPage);
  const known = !loading && list.health?.error == null;
  if (known && more !== list.hasNextPage) setMore(list.hasNextPage);
  const complete = known ? !list.hasNextPage : !more;
  useEffect(() => onRows(rows, complete), [onRows, rows, complete]);

  const { size: rowSize, probe } = useRowSize();
  const keepPlace = useKeepPlace(rows, rowSize);

  // An action that takes a row away or brings it back, or sends the member back
  // to this list, asks it to focus the row that took its conversation's place,
  // or that row itself while it is listed. Not while the first page loads,
  // which would leave no row to focus.
  const focusKey = listKey(place, account);
  const asked = useAskedRow({
    key: focusKey,
    loaded: !list.isLoading && !list.isIdle,
    rowFor: (request) => {
      const index = nextRow(rows, request);
      return index === undefined ? undefined : rows[index].id;
    },
  });

  // A row's action runs as the reading pane's toolbar runs it, the open
  // row's too.
  const { act: rowAction } = useAct(
    { client, conversations, placeCounts },
    {
      places: [place],
      account,
      key: focusKey,
      back: linkOptions({ to: "/mail/$place", params: { place }, search: { account } }),
    },
    openId,
  );

  // Scrolled down, the newest row shown holds the list; back at the top
  // with nothing waiting, it is live again.
  const onScroll = (event: UIEvent<HTMLDivElement>) => {
    const box = event.currentTarget;
    if (box.scrollTop > 0 && anchor === null && newest !== undefined) setAnchor(newest);
    else if (box.scrollTop <= 0 && anchor !== null && hidden === 0) setAnchor(null);
  };

  const newCount = useCountNewConversations(
    { place, account, after: new Date(anchor ?? 0).toISOString() },
    { query: { enabled: anchor !== null, refetchInterval: newCountEveryMs } },
  );
  const waiting = anchor === null ? 0 : Math.max(hidden, newCount.data?.data.count ?? 0);
  // How many times the member has shown new conversations: each time,
  // the list is drawn anew, at its top, so focus, which the pressed button
  // leaves to the list as it goes, lands on its newest row.
  const [shown, setShown] = useState(0);
  const [showing, setShowing] = useState(false);
  // 1. Read the newest page first: the count can be ahead of the list.
  // refreshNewest reads the open conversation too, and a refresh that starts
  // meanwhile takes its reads over, so either can hold this step. It ends as
  // the reads fail, and at once while offline; one already sent as the
  // connection drops holds it until that is back.
  // 2. Show every row, in a list drawn anew.
  const showNew = async () => {
    setShowing(true);
    await refreshNewest(client);
    setAnchor(null);
    setShown((n) => n + 1);
    setShowing(false);
  };

  const now = useToday();
  const [openStore] = useState(() => createOpenStore(openId));
  useEffect(() => openStore.set(openId), [openStore, openId]);
  // The list picks as search results do (usePickingGrid).
  const pickingGrid = usePickingGrid({
    picking,
    rows,
    hrefOf: conversationHref,
  });
  const readAhead = useRestIntent((id) => {
    void router.preloadRoute(conversationHref(id));
  });

  const error = firstError(list.health);
  // A page kept signed out to copy from (watchSessionEnd): its banner says
  // why nothing loads; amplop is answering, and Try again could only empty
  // the rows kept to copy from.
  const keptSignedOut = useKeptSignedOut();

  // The page that Try again reads, the list's first or an older one: a
  // first page's rows come just before this clears, and must not show the
  // older page's failure.
  const [retrying, setRetrying] = useState<"first" | "older">();
  // Whether the latest try was the list's own, which shows nothing: the
  // failure and its Try again stay as they are until it works, since
  // "Trying again..." at each poll would come and go, and be read out, with
  // nobody pressing.
  const [quiet, setQuiet] = useState(false);
  // NOTE: TanStack DB doesn't tell React as its read starts to wait, so the
  // list asks the connection, not useReadFailure. A read already sent as the
  // connection drops is then said to wait until it fails.
  const online = useOnline();
  const retryState = retrying !== undefined && !quiet && (online ? "running" : "paused");
  // The failure, the rows, and the member's place in them stay until the
  // new read answers (reload).
  //
  // NOTE: an older page needs the reload first. After a page failed, the
  // next fetchNextPage asks for the whole place, which amplop refuses
  // (WholePlaceRefused); a reload reads the rows shown again, and then
  // fetchNextPage asks for the next page alone. It can go once
  // https://github.com/TanStack/db/issues/2165 is fixed, or with TanStack
  // DB's paging (https://github.com/akhdanfadh/amplop/issues/3).
  const readAgain = async () => {
    const failed = list.data.length > 0 ? "older" : "first";
    setRetrying(failed);
    try {
      await list.collection?.reload();
      if (failed === "older") await list.fetchNextPage();
    } catch {
      // The list's health holds the new failure, as it held the last.
    }
    setRetrying(undefined);
  };
  // What Try again does. Pressed while the list's own try runs, it joins that
  // one, which then shows.
  const retry = () => {
    setQuiet(false);
    void readAgain();
  };
  // A load for older rows failed, e.g. the place's next page; the rows
  // already shown stay, or none is left of them, after an action on all.
  const olderFailed =
    (list.data.length > 0 || more) && (retrying === "older" || list.health?.error != null);
  const refreshing = list.isSyncError && !olderFailed && !keptSignedOut;
  // A list that could not read its rows in order, e.g. as TanStack DB asked
  // for the whole place, which amplop refuses, says so, never that the place
  // is empty; so does one whose first page met an ended session on a page
  // kept to copy from.
  const unordered = error instanceof WholePlaceRefused;
  const firstPageFailed = list.isLoadingError && error instanceof ApiError;
  // The list tries again itself once a page of a list is read, e.g. by the
  // next poll: amplop answers again. Not during a try, nor for a failed older
  // page: a reload reads every page shown, each of which would start the next
  // try.
  //
  // NOTE: TanStack DB keeps a failed first page's error when a later read of
  // its query succeeds (seen in a run). If that changes, the list needs
  // no try of its own.
  const waits = retrying === undefined && firstPageFailed;
  const retryQuietly = useEffectEvent(() => {
    setQuiet(true);
    void readAgain();
  });
  useEffect(() => (waits ? onListRead(client, () => retryQuietly()) : undefined), [client, waits]);
  if ((firstPageFailed || unordered) && list.data.length === 0) {
    return (
      <FirstPageFailure
        quiet={quiet}
        failure={{
          error: error instanceof ApiError ? error : null,
          retrying: retryState,
          retry,
        }}
      />
    );
  }
  if (list.isLoading || list.isIdle || list.isCleanedUp) return <Placeholder />;
  if (rows.length === 0 && !complete && loading && online) return <Placeholder />;
  if (rows.length === 0 && complete) {
    return (
      <EmptyList
        place={place}
        placeName={placeName}
        account={account === undefined ? undefined : accountsById.get(account)}
        accounts={accountList}
      />
    );
  }

  const ringed = account === undefined && (accountList?.length ?? 0) > 1;
  function conversationHref(id: string) {
    return linkOptions({
      to: "/mail/$place/$conversationId",
      params: { place, conversationId: id },
      search: { account },
    });
  }

  // star stars or unstars a conversation as perform runs an action: every
  // list shows it at once, and a refusal or failure puts it back and says
  // why (DESIGN.md "Feedback"). No Undo: the star stays in view.
  const star = (conversation: Conversation, starred: boolean) => {
    void perform({
      mail: { client, conversations, placeCounts },
      conversations: [conversation],
      act: starred ? "star" : "unstar",
    });
  };

  // Focus resting on a row reads its conversation ahead, as hovering does.
  const onFocus = (event: FocusEvent) => {
    const row =
      event.target instanceof Element ? event.target.closest("[data-conversation]") : null;
    const id = row?.getAttribute("data-conversation");
    if (id) readAhead.rest(id);
  };

  return (
    <div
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
      {/* Always present, so a screen reader hears its words change. */}
      <output
        className={cn(
          "text-sm text-muted-foreground",
          refreshing ? "border-b px-4 py-2" : "sr-only",
        )}
      >
        {refreshing ? refreshFailed(clock(conversations.utils.dataUpdatedAt)) : ""}
      </output>
      <div className="relative flex min-h-0 flex-1 flex-col">
        {waiting > 0 && (
          <div className="pointer-events-none absolute inset-x-0 top-2 z-10 flex justify-center px-2">
            <Button
              size="sm"
              className="pointer-events-auto animate-in shadow-popover duration-200 ease-standard fade-in-0 slide-in-from-top-2"
              isPending={showing}
              working={showingNew}
              onPress={() => void showNew()}
            >
              <ArrowUpIcon aria-hidden="true" />
              {newConversations(waiting)}
            </Button>
          </div>
        )}
        <RowLabelsContext value={rowLabels}>
          <PickingContext value={pickingGrid.picks}>
            <GridList
              key={shown}
              ref={keepPlace.ref}
              aria-label={listName}
              rowSize={rowSize}
              {...asked}
              {...pickingGrid.gridProps}
              onScroll={onScroll}
              className="min-h-0 flex-1"
            >
              <Collection items={rows} dependencies={[now, accountsById, ringed, changers]}>
                {(conversation) => (
                  <ConversationRow
                    conversation={conversation}
                    account={rowAccount(accountsById.get(conversation.accountId))}
                    ringed={ringed}
                    // Outside the Inbox, e.g. in All mail, the chip tells a
                    // conversation still there from an archived one, as
                    // Gmail's list does.
                    markInbox={place !== "inbox"}
                    href={conversationHref(conversation.id)}
                    openStore={openStore}
                    now={now}
                    // React Aria's links never preload: the router reads the
                    // conversation ahead, as its own Link would.
                    onRest={() => readAhead.rest(conversation.id)}
                    onLeave={readAhead.leave}
                    onStar={(starred) => star(conversation, starred)}
                    list={place}
                    changers={changers}
                    onAction={(action) => rowAction(conversation, action)}
                  />
                )}
              </Collection>
              {/* After a failed page, nothing loads by itself again: the
              failure below offers Try again. */}
              {!complete && online && !olderFailed ? (
                <GridListLoadMore
                  isLoading={loading}
                  onLoadMore={() => void list.fetchNextPage()}
                  className="justify-center"
                >
                  <Spinner />
                  <span className="sr-only">{listLoadingMore}</span>
                </GridListLoadMore>
              ) : (
                !olderFailed && (
                  <GridListEnd>
                    {complete
                      ? listEnd
                      : "You're offline. Older conversations load when the connection returns."}
                  </GridListEnd>
                )
              )}
            </GridList>
          </PickingContext>
        </RowLabelsContext>
      </div>
      {olderFailed && !keptSignedOut && (
        <div role="alert" className="flex flex-wrap items-center gap-3 border-t px-4 py-2 text-sm">
          <p className="flex-1">{olderFailedText}</p>
          <RetryButton size="sm" besideText retrying={retryState} onRetry={retry} />
        </div>
      )}
    </div>
  );
}

/**
 * FirstPageFailure says that the list's first page failed, failure. Once the
 * list has tried again by itself (quiet), it keeps the request reference it
 * showed, until a press.
 */
function FirstPageFailure({
  failure,
  quiet,
}: {
  failure: ReadFailure<ApiError>;
  quiet: boolean;
}): ReactElement {
  const [shown, setShown] = useState(failure.error);
  if (!quiet && shown !== failure.error) setShown(failure.error);
  return (
    <div className="p-4">
      <ReadError message={listFailed} failure={{ ...failure, error: shown }} />
    </div>
  );
}

/**
 * Placeholder stands for a list whose first page is loading: rows shaped
 * like real ones, shown only after 300 ms so a quick load shows nothing
 * (pending-delay). Busy, so focus goes on to the rows when they come
 * (standInFor).
 */
export function Placeholder(): ReactElement {
  return (
    <div aria-busy="true" className="flex min-h-0 flex-1 pending-delay flex-col overflow-hidden">
      {Array.from({ length: placeholderRows }, (_, index) => (
        <div key={index} aria-hidden="true" className="flex h-19 shrink-0 gap-3 border-b px-4 py-2">
          <Skeleton className="size-9 rounded-full" />
          <div className="flex flex-1 flex-col justify-center gap-2">
            <Skeleton className="h-3 w-1/3" />
            <Skeleton className="h-3 w-2/3" />
            <Skeleton className="h-3 w-5/6" />
          </div>
        </div>
      ))}
    </div>
  );
}

/**
 * EmptyList says why a list has nothing, with the next step if there is
 * one: no account yet, the account (or one of them) still syncing, or
 * nothing there.
 */
function EmptyList({
  place,
  placeName,
  account,
  accounts,
}: {
  place: Place;
  placeName: string;
  account: ListedAccountOutput | undefined;
  accounts: ListedAccountOutput[] | undefined;
}): ReactElement {
  if (accounts?.length === 0) {
    return (
      <Empty className="px-4">
        <EmptyTitle>{noAccountsTitle}</EmptyTitle>
        <EmptyDescription>{noAccountsText}</EmptyDescription>
        <EmptyContent>
          <Link
            href={linkOptions({ to: "/settings/connected-accounts" })}
            className={buttonVariants()}
          >
            {connectGmail}
          </Link>
        </EmptyContent>
      </Empty>
    );
  }
  const name = account && accountName(account);
  const stillCopying = account ? syncing(account) : (accounts ?? []).some(syncing);
  return (
    <Empty className="px-4">
      <EmptyTitle>{emptyTitle(place, placeName)}</EmptyTitle>
      {stillCopying && <EmptyDescription>{stillSyncing(name)}</EmptyDescription>}
    </Empty>
  );
}

/**
 * syncing reports whether account's first copy of its mail is still
 * under way.
 */
export function syncing(account: ListedAccountOutput): boolean {
  return account.sync.status === "waiting" || account.sync.status === "running";
}

/**
 * RowLoads is what a list's collection says of its reads.
 */
type RowLoads = {
  readonly isLoadingSubset: boolean;
  on: (event: "loadingSubset:change", heard: () => void) => () => void;
};

/**
 * useLoading reports whether loads is reading more rows, also while that read
 * waits for the connection. Its isLoadingSubset is among what the NOTE of
 * createGuesses says to check after an upgrade.
 */
function useLoading(loads: RowLoads | undefined): boolean {
  const subscribe = useCallback(
    (heard: () => void) => loads?.on("loadingSubset:change", heard) ?? (() => undefined),
    [loads],
  );
  return useSyncExternalStore(subscribe, () => loads?.isLoadingSubset ?? false);
}

/**
 * rowAccount returns what a row shows of account, if the list knows it.
 */
export function rowAccount(account: ListedAccountOutput | undefined): RowAccount | undefined {
  return account && { color: account.color, email: account.email, name: account.name };
}

/**
 * firstError returns the cause of the first problem in a live query's
 * health tree, e.g. the ApiError of a failed page.
 */
function firstError(node: HealthNode | undefined): unknown {
  if (!node) return undefined;
  const problem = node.error ?? node.failureReason;
  if (problem) return problem.cause;
  for (const source of node.sources) {
    const cause = firstError(source);
    if (cause !== undefined) return cause;
  }
  return undefined;
}

/**
 * clock returns the time of day at ms, as amplop writes one.
 */
function clock(ms: number): string {
  return clockTime.format(ms);
}
