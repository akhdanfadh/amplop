import { useEffect, useMemo, useState, type ReactElement, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { linkOptions } from "@tanstack/react-router";
import { inArray, useLiveQuery } from "@tanstack/react-db";
import { Button as AriaButton } from "react-aria-components";
import { useListConnectedAccounts } from "@/api/generated/amplop";
import { isSessionEnded } from "@/api/session";
import { useReadFailure } from "@/api/read-failure";
import { ApiError } from "@/api/transport";
import { accountName } from "@/components/account-mark";
import { ReadError } from "@/components/read-error";
import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyTitle } from "@/components/ui/empty";
import { useOnline } from "@/hooks/use-online";
import type { ReaderList } from "./act";
import { ConversationGrid, type Older } from "./grid";
import { nextResult, useAskedRow } from "./focus-request";
import { Placeholder, syncing } from "./list";
import { holdFound, mailData, toConversation, type Conversation } from "./mail-data";
import type { Picking } from "./picking";
import { searchPlace } from "./places";
import { inList } from "./rules";
import {
  filtered,
  mostResults,
  searchParams,
  searchPlaces,
  searches,
  tooLong,
  useSearchResults,
  withSpamAndTrash,
  mostWords,
  words,
  type FilterChange,
  type SearchFilters,
} from "./search";
import { SearchSentence } from "./search-filters";
import {
  clearFilters,
  noMatches,
  olderResultsFailed,
  resultsCount,
  resultsEnd,
  resultsLoadingMore,
  resultsName,
  resultsOffline,
  searchBusy,
  searchFailed,
  searchOffline,
  searchPrompt,
  searchSpamTrashToo,
  searchThemToo,
  spamTrashLeftOut,
  stillCopying,
  wordsTooLong,
} from "./text";

const unavailable = 503;

/**
 * SearchResults is a search's results in place of a list: the filters as a
 * sentence, how many conversations matched, then the conversations, most
 * relevant first, each shown through its best-matching message with the
 * matched words marked, 50 at a time as the member scrolls. filters and
 * account are the search; onChange changes them; openId is the conversation
 * the reading pane shows; focusKey names the list for its focus requests.
 * Results are picked in the grid (ConversationGrid), picking holding the
 * picks; while any is picked, bar, the picking bar, takes the
 * sentence's place (none on a phone, where it is in the top bar), so the
 * filters can't change the results mid-pick. onRows hears the results shown
 * and whether they have all loaded.
 */
export function SearchResults({
  filters,
  account,
  onChange,
  openId,
  focusKey,
  picking,
  bar,
  onRows,
}: {
  filters: SearchFilters;
  account: number | undefined;
  onChange: (change: FilterChange) => void;
  openId: string | undefined;
  focusKey: string;
  picking: Picking;
  bar: ReactNode;
  onRows: (rows: readonly Conversation[], complete: boolean) => void;
}): ReactElement {
  const client = useQueryClient();
  const [{ conversations, placeCounts }] = useState(() => mailData(client));
  const accounts = useListConnectedAccounts().data?.data.accounts;
  const asks = searches(filters);
  const params = useMemo(() => searchParams(filters, account), [filters, account]);
  const search = useSearchResults(params, asks);
  const failure = useReadFailure(search);
  const online = useOnline();
  // None after a search failed: as Try again runs, TanStack Query gives the
  // results of the search before.
  const data = failure.error && search.isPlaceholderData ? undefined : search.data;
  // Each conversation once: pages are offsets into a ranking a sync can
  // shift between them, so a later page can repeat an earlier one's last.
  const found = useMemo(() => {
    const seen = new Set<string>();
    return (data?.pages.flatMap((page) => page.data.results) ?? []).filter((f) => {
      if (seen.has(f.conversation.id)) return false;
      seen.add(f.conversation.id);
      return true;
    });
  }, [data]);
  const total = data?.pages[0]?.data.total ?? 0;

  // The results join the mail collection, as a load of their IDs that
  // reads what the search found (holdFound), so an action shows on them at
  // once; their order and matches stay the search's.
  const ids = useMemo(() => {
    holdFound(
      conversations,
      found.map((f) => toConversation(f.conversation)),
    );
    return found.map((f) => f.conversation.id);
  }, [conversations, found]);
  const live = useLiveQuery((q) =>
    ids.length === 0
      ? undefined
      : q.from({ c: conversations }).where(({ c }) => inArray(c.id, ids)),
  );
  const places = searchPlaces(filters);
  // A new page or a new answer is a new load of IDs, which starts out
  // loading: meanwhile each row is the collection's, as an action left it,
  // else as the search found it, so the list stays drawn, scrolled and
  // focused where it was.
  const loading = live.isLoading;
  const rows = useMemo(() => {
    const byId = loading ? undefined : new Map((live.data ?? []).map((row) => [row.id, row]));
    // A result an action took out of the places searched leaves, as it
    // would leave a place's list.
    return found.flatMap((f) => {
      const row = byId
        ? byId.get(f.conversation.id)
        : (conversations.get(f.conversation.id) ?? toConversation(f.conversation));
      return row && inList(row, places, account) ? [row] : [];
    });
  }, [found, live.data, loading, places, account, conversations]);

  const matches = useMemo(() => new Map(found.map((f) => [f.conversation.id, f.match])), [found]);

  // As a place's list does, but by the search's order, not by date.
  const asked = useAskedRow({
    key: focusKey,
    loaded: true,
    rowFor: (request) => nextResult(ids, new Set(rows.map((row) => row.id)), request),
  });
  // The search the results on screen are of: the one before, until this one
  // has results.
  const thisSearch = JSON.stringify(params);
  const [shownSearch, setShownSearch] = useState(thisSearch);
  if (data && !search.isPlaceholderData && shownSearch !== thisSearch) setShownSearch(thisSearch);
  const complete = !search.hasNextPage;
  useEffect(() => onRows(rows, complete), [onRows, rows, complete]);
  // Whether a result on screen is picked, as the place page decides the
  // bar's heading by: the pick of a result that just left doesn't keep the
  // bar in the sentence's place.
  const picked = rows.some((row) => picking.ids.has(row.id));

  const error = failure.error instanceof ApiError ? failure.error : null;
  // An ended session, which the session-end rule answers: the results
  // shown stay, to copy from while a reply is kept.
  const expired = isSessionEnded(error);

  const scope = account === undefined ? accounts : accounts?.filter((a) => a.id === account);
  const copying = (scope ?? []).filter(syncing);
  const leavesOutSpamTrash = !places.includes("spam") && !places.includes("trash");
  // Offered only while the places with Spam and Trash fit the API's limit.
  const spamTrash = leavesOutSpamTrash ? withSpamAndTrash(filters.place) : undefined;
  const searchSpamTrash = () => onChange({ place: spamTrash });

  const header = (
    <div className="flex shrink-0 flex-col gap-0.5 border-b px-4 py-2">
      <SearchSentence filters={filters} account={account} onChange={onChange} />
      {asks && data && (
        <p className="text-xs/5 text-muted-foreground">
          <output>{resultsCount(total, mostResults)}</output>
          {leavesOutSpamTrash && (
            <>
              {" · "}
              {spamTrashLeftOut}
              {spamTrash && (
                <>
                  {" "}
                  <AriaButton
                    onPress={searchSpamTrash}
                    className="cursor-default rounded-xs font-medium text-foreground underline underline-offset-2 outline-none data-focus-visible:focus-ring pointer-coarse:py-3"
                  >
                    {searchThemToo}
                  </AriaButton>
                </>
              )}
            </>
          )}
        </p>
      )}
    </div>
  );

  let body: ReactElement;
  if (tooLong(filters.q)) {
    body = (
      <Empty className="px-4">
        <EmptyDescription>{wordsTooLong(mostWords)}</EmptyDescription>
      </Empty>
    );
  } else if (!asks) {
    body = (
      <Empty className="px-4">
        <EmptyDescription>{searchPrompt}</EmptyDescription>
      </Empty>
    );
  } else if (failure.error && !data && !expired) {
    body = (
      <div className="p-4">
        <ReadError message={failureText(error)} failure={{ ...failure, error }} />
      </div>
    );
  } else if (!data) {
    body = <Placeholder />;
  } else if (total === 0 || (rows.length === 0 && !search.hasNextPage)) {
    body = (
      <Empty className="px-4">
        {/* The words as typed, which can hold a long unbroken word. */}
        <EmptyTitle tabIndex={-1} className="wrap-anywhere">
          {noMatches(words(filters.q))}
        </EmptyTitle>
        {copying.length > 0 && (
          <EmptyDescription>{stillCopying(copying.map(accountName))}</EmptyDescription>
        )}
        {(filtered(filters) || spamTrash) && (
          <EmptyContent>
            {filtered(filters) ? (
              <Button
                variant="outline"
                onPress={() =>
                  onChange({
                    place: undefined,
                    from: undefined,
                    date: undefined,
                    since: undefined,
                    before: undefined,
                    has: undefined,
                  })
                }
              >
                {clearFilters}
              </Button>
            ) : (
              <Button variant="outline" onPress={searchSpamTrash}>
                {searchSpamTrashToo}
              </Button>
            )}
          </EmptyContent>
        )}
      </Empty>
    );
  } else {
    const readerList: ReaderList = {
      places,
      account,
      key: focusKey,
      back: linkOptions({
        to: "/mail/$place",
        params: { place: searchPlace },
        search: { ...filters, account },
      }),
    };
    const older: Older = search.isFetchNextPageError
      ? {
          state: "failed",
          says: olderResultsFailed,
          retrying: failure.retrying,
          retry: () => void search.fetchNextPage(),
        }
      : !search.hasNextPage
        ? { state: "end", says: resultsEnd }
        : online
          ? {
              state: "more",
              says: resultsLoadingMore,
              loading: search.isFetchingNextPage,
              load: () => void search.fetchNextPage(),
            }
          : { state: "offline", says: resultsOffline };
    body = (
      <ConversationGrid
        // A new search's results start at their top, the keyboard on the
        // first.
        key={shownSearch}
        name={resultsName}
        mail={{ client, conversations, placeCounts }}
        list={readerList}
        rows={rows}
        matches={matches}
        hrefOf={(row) =>
          linkOptions({
            to: "/mail/$place/$conversationId",
            params: { place: searchPlace, conversationId: row.id },
            search: { ...filters, account, message: matches.get(row.id)?.messageId },
          })
        }
        openId={openId}
        picking={picking}
        asked={asked}
        older={older}
      />
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {picked ? bar : header}
      {body}
    </div>
  );
}

/**
 * failureText says why a search failed: the server busy, no connection,
 * or another failure.
 */
function failureText(error: ApiError | null): string {
  if (error?.status === unavailable) return searchBusy;
  if (error?.kind === "network") return searchOffline;
  return searchFailed;
}
