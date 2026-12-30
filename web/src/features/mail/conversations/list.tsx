import {
  useCallback,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useMemo,
  useState,
  useSyncExternalStore,
  type ReactElement,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import { linkOptions } from "@tanstack/react-router";
import { createLiveQueryCollection, useLiveQuery } from "@tanstack/react-db";
import type { HealthNode } from "@tanstack/db";
import { Link } from "react-aria-components";
import { ArrowUpIcon } from "lucide-react";
import { useCountNewConversations, useListConnectedAccounts } from "@/api/generated/amplop";
import type { ListedAccountOutput } from "@/api/generated/model/listedAccount.zod";
import type { ReadFailure } from "@/api/read-failure";
import { ApiError } from "@/api/transport";
import { accountName } from "@/components/account-mark";
import { useOnline } from "@/hooks/use-online";
import { ReadError } from "@/components/read-error";
import { Button, buttonVariants } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { useKeptSignedOut } from "@/api/session-end";
import { cn } from "@/lib/cn";
import {
  currentMail,
  mailData,
  onListRead,
  readFailedAgain,
  refreshNewest,
  type Conversation,
  type Conversations,
} from "./mail-data";
import type { ReaderList } from "./act";
import { useActedRows } from "./acted-rows";
import { ConversationGrid, type Older } from "./grid";
import { listKey, nextRow, useAskedRow } from "./focus-request";
import type { Picking } from "./picking";
import type { Place } from "./places";
import { inList, placeWhere } from "./rules";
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
 * hears the rows shown and whether the list has reached its end. Another place or
 * account takes a new key: the list reads those it was first drawn with.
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
  // Taken once: after sign-out drops the member's mail, this list, still
  // drawn for a moment, must not start a new collection and read again.
  const [{ conversations, placeCounts }] = useState(() => mailData(client));
  const accounts = useListConnectedAccounts();
  const accountList = accounts.data?.data.accounts;
  // The list's live query, and how many rows of it show: it holds one more,
  // which says whether older ones follow. After a page failed, a new one takes
  // the place of the former (readAgain).
  const [live, setLive] = useState<{
    query: ListQuery;
    size: number;
    former?: ListQuery;
  }>(() => ({
    query: openList({ conversations, place, account, size: pageSize }),
    size: pageSize,
  }));
  // Ended as soon as the new one shows: until then its failed reads count as
  // failures of mail's data, for which every list says "Couldn't refresh.".
  useLayoutEffect(() => void live.former?.cleanup(), [live.former]);
  const list = useLiveQuery(live.query);
  const loaded = useMemo(() => list.data.slice(0, live.size), [list.data, live.size]);
  const hasNextPage = list.data.length > live.size;
  const loadOlder = async () => {
    const size = live.size + pageSize;
    try {
      await live.query.utils.setWindow({ offset: 0, limit: size + 1 });
    } catch {
      // The list's health holds the failure.
      return;
    }
    setLive((now) => ({ ...now, size }));
  };

  const loading = useLoading(list.collection);
  // Whether the place has rows after those loaded.
  //
  // NOTE: hasNextPage is false also while such rows are being read, e.g. once
  // an action took every row loaded, and after that read failed. The last
  // answer known then stands (more).
  const [more, setMore] = useState(hasNextPage);
  const known = !loading && list.health?.error == null;
  if (known && more !== hasNextPage) setMore(hasNextPage);
  const complete = known ? !hasNextPage : !more;
  const acted = useActedRows(loaded, { complete, conversations, place });

  // The newest date shown while the member is scrolled down; newer rows
  // wait behind the "N new conversations" button. null shows them all.
  //
  // DESIGN: applied here, never in the query: as a date bound in the
  // query, TanStack DB reads the whole place each time it moves.
  const [anchor, setAnchor] = useState<number | null>(null);
  const rows = useMemo(
    () =>
      anchor === null || !acted.some((row) => row.dateMs > anchor)
        ? acted
        : acted.filter((row) => row.dateMs <= anchor),
    [acted, anchor],
  );
  // Every row the member saw has left, and no older one follows: nothing is
  // left to hold in place, so the new ones show.
  if (rows.length === 0 && acted.length > 0 && complete) setAnchor(null);
  const hidden = acted.length - rows.length;
  const newest = acted[0]?.dateMs;
  useEffect(() => onRows(rows, complete), [onRows, rows, complete]);

  // An action that takes a row away or brings it back, or sends the member back
  // to this list, asks it to focus the row that took its conversation's place,
  // or that row itself while it is listed. Not while the first page loads,
  // which would leave no row to focus.
  const key = listKey(place, account);
  const asked = useAskedRow({
    key,
    loaded: !list.isLoading && !list.isIdle,
    rowFor: (request) => {
      const index = nextRow(rows, request);
      return index === undefined ? undefined : rows[index].id;
    },
  });

  // Scrolled down, the newest row shown holds the list; back at the top
  // with nothing waiting, it is live again.
  const onScroll = (top: number) => {
    if (top > 0 && anchor === null && newest !== undefined) setAnchor(newest);
    else if (top <= 0 && anchor !== null && hidden === 0) setAnchor(null);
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

  // Why the latest try failed: list.health holds the failure before it.
  const [missed, setMissed] = useState<unknown>();
  const error = missed ?? firstError(list.health);
  // A page kept signed out to copy from (watchSessionEnd): its banner says
  // why nothing loads.
  const keptSignedOut = useKeptSignedOut();

  const [retrying, setRetrying] = useState(false);
  // Whether the latest try was the list's own, which shows nothing: the
  // failure and its Try again stay as they are until it works, since
  // "Trying again..." at each poll would come and go, and be read out, with
  // nobody pressing.
  const [quiet, setQuiet] = useState(false);
  // NOTE: TanStack DB doesn't tell React as its read starts to wait, so the
  // list asks the connection, not useReadFailure. A read already sent as the
  // connection drops is then said to wait until it fails.
  const online = useOnline();
  const retryState = retrying && !quiet && (online ? "running" : "paused");
  // Reads the pages that failed again, and then the list anew. Until that has
  // come, and when it fails, the rows shown, the member's place in them, and the
  // failure stay.
  //
  // NOTE: a new live query, neither the next page nor reload() of the one that
  // shows. After a page failed, TanStack DB mends a live query only by asking
  // for the whole place, which amplop refuses (WholePlaceRefused), and a reload
  // that comes to that never settles. The first load of a new one settles, but
  // for a rare fault of the library, which then reads on without end
  // (https://github.com/akhdanfadh/amplop/issues/362). This can go once
  // https://github.com/TanStack/db/issues/2165 is fixed, or with TanStack DB's
  // paging (https://github.com/akhdanfadh/amplop/issues/3).
  const readAgain = async () => {
    setRetrying(true);
    try {
      // 1. Read what failed: while it can't be read, a try costs that load alone.
      // It is one page, or, after new mail, every row shown, which TanStack DB
      // then reads again as one load.
      await readFailedAgain(client);
      // The member's mail was dropped meanwhile, e.g. at sign-out, and this list is
      // about to go: a new one would read mail for nobody.
      if (currentMail(client)?.conversations !== conversations) return;
      // 2. Read the list anew, a page longer once it has loaded, also with no row
      // left: of the length read before, TanStack Query would give the page it
      // kept, whose rows have left.
      const size = list.isReady ? live.size + pageSize : live.size;
      const next = openList({ conversations, place, account, size });
      try {
        await next.preload();
      } catch (err) {
        // Otherwise each check for new mail would read this list too.
        await next.cleanup();
        throw err;
      }
      setLive({ query: next, size, former: live.query });
      setMissed(undefined);
    } catch (err) {
      setMissed(err);
    }
    setRetrying(false);
  };
  // What Try again does. Pressed while the list's own try runs, it joins that
  // one, which then shows.
  const retry = () => {
    setQuiet(false);
    if (!retrying) void readAgain();
  };
  // A page could not be read: the list loads nothing more until it is read
  // again.
  const stopped = list.health?.error != null;
  // A load for older rows failed, e.g. the place's next page; the rows
  // already shown stay.
  const olderFailed = acted.length > 0 && stopped;
  const refreshing = list.isSyncError && !olderFailed && !keptSignedOut;
  // The list tries again itself once a page of a list is read, e.g. by the
  // next poll: amplop answers again. Not during a try, whose own reads would
  // start the next one.
  //
  // NOTE: TanStack DB keeps a failed page's error when a later read of
  // its query succeeds (seen in a run). If that changes, the list needs
  // no try of its own.
  const waits = !retrying && stopped;
  const retryQuietly = useEffectEvent(() => {
    setQuiet(true);
    void readAgain();
  });
  useEffect(() => (waits ? onListRead(client, () => retryQuietly()) : undefined), [client, waits]);
  // A list with an error and no rows says that it failed, never that the place
  // is empty: its first page failed, or met an ended session on a page kept to
  // copy from; TanStack DB asked for the whole place, which amplop refuses; or
  // its last rows left while what follows could not be read.
  if (stopped && acted.length === 0) {
    return (
      <ListFailure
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
    // Every row the list had left while new mail waits for its read: not empty.
    // React does not track this look at conversations; useActedRows draws the list
    // again as they change.
    const newMailWaits = [...conversations.values()].some((row) => inList(row, [place], account));
    if (newMailWaits) return <Placeholder />;
    return (
      <EmptyList
        place={place}
        placeName={placeName}
        account={accountList?.find((a) => a.id === account)}
        accounts={accountList}
      />
    );
  }

  const readerList: ReaderList = {
    places: [place],
    account,
    key,
    back: linkOptions({ to: "/mail/$place", params: { place }, search: { account } }),
  };
  const older: Older = olderFailed
    ? { state: "failed", says: olderFailedText, retrying: retryState, retry }
    : complete
      ? { state: "end", says: listEnd }
      : online
        ? { state: "more", says: listLoadingMore, loading, load: () => void loadOlder() }
        : {
            state: "offline",
            says: "You're offline. Older conversations load when the connection returns.",
          };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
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
        <ConversationGrid
          key={shown}
          name={listName}
          mail={{ client, conversations, placeCounts }}
          list={readerList}
          rows={rows}
          hrefOf={(row) =>
            linkOptions({
              to: "/mail/$place/$conversationId",
              params: { place, conversationId: row.id },
              search: { account },
            })
          }
          openId={openId}
          picking={picking}
          asked={asked}
          older={older}
          onScroll={onScroll}
        />
      </div>
    </div>
  );
}

/**
 * ListQuery is the live query of a list's conversations.
 */
type ListQuery = ReturnType<typeof openList>;

/**
 * openList returns a live query of the first size conversations of a place, of
 * account alone when given, newest first, and one more, which tells whether
 * older ones follow. It reads nothing until it is shown or preloaded.
 */
function openList({
  conversations,
  place,
  account,
  size,
}: {
  conversations: Conversations;
  place: Place;
  account: number | undefined;
  size: number;
}) {
  return createLiveQueryCollection({
    // Ends as soon as nothing shows it, as useLiveQuery's own do: for the 5 s
    // of the default, each check would read a list the member left too.
    gcTime: 1,
    query: (q) =>
      q
        .from({ c: conversations })
        .where(({ c }) => placeWhere(c, place, account))
        .orderBy(({ c }) => c.dateMs, "desc")
        .orderBy(({ c }) => c.id, { direction: "desc", stringSort: "lexical" })
        .limit(size + 1),
  });
}

/**
 * ListFailure says that the list could not be read, by failure, and has no
 * rows to show. Once the list has tried again by itself (quiet), it keeps the
 * request reference it showed, until a press.
 */
function ListFailure({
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
function useLoading(loads: RowLoads): boolean {
  const subscribe = useCallback(
    (heard: () => void) => loads.on("loadingSubset:change", heard),
    [loads],
  );
  return useSyncExternalStore(subscribe, () => loads.isLoadingSubset);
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
