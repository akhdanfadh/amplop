import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
  type RefObject,
} from "react";
import { useNavigate } from "@tanstack/react-router";
import { ArrowLeftIcon, SearchIcon } from "lucide-react";
import { AccountMark, accountName } from "@/components/account-mark";
import { useTopBarSlot } from "@/components/top-bar-slot";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipTrigger } from "@/components/ui/tooltip";
import { useFocusOnOpen } from "@/hooks/use-focus-on-open";
import { useLayout } from "@/hooks/use-layout";
import { canHoldFocus, useFocusHome } from "@/lib/focus-home";
import { CheckMail } from "./check-mail";
import { listKey } from "./focus-request";
import type { Conversation } from "./mail-data";
import { ConversationList } from "./list";
import { MailPanes } from "./panes";
import { usePicking } from "./picking";
import { PickingBar } from "./picking-bar";
import { UndoBar } from "./undo";
import { isViewPlace, searchPlace, type Place } from "./places";
import { labelPath, usePlaceCounts } from "./place-counts";
import { searchPlaces, type FilterChange, type SearchFilters } from "./search";
import { SearchBox, useSearchBox } from "./search-box";
import { SearchResults } from "./search-results";
import { closeSearch, openSearch, placeName, searchPlaceholder } from "./text";

/**
 * PlaceAccount is the account a place's list is filtered to.
 */
export type PlaceAccount = { id: number; color: number; email: string; name: string | null };

/**
 * PlacePage is a place's mail: its conversation list beside reader, the
 * reading pane, with the search box above the list. name is the place's
 * name, its heading, and ownName its own name, a label's without its
 * parents (name by default); account, when given, the one account the
 * list shows; openId the conversation reader holds. pane says what was
 * opened: the list, with nothing in the reading pane, or the reader, e.g.
 * a conversation or Page not found. search, on /mail/search, is the
 * search whose results take the list's place.
 *
 * DESIGN: one page for a place and its search, so the box, typed in on a
 * place, is still the same box, focused, once its words open the results.
 */
export function PlacePage({
  place,
  name,
  ownName = name,
  account,
  openId,
  pane,
  reader,
  search,
}: {
  place: Place;
  name: string;
  ownName?: string;
  account: PlaceAccount | undefined;
  openId: string | undefined;
  pane: "list" | "reader";
  reader: ReactNode;
  search?: SearchFilters;
}): ReactElement {
  const navigate = useNavigate();
  const headingRef = useRef<HTMLHeadingElement>(null);
  const boxRef = useRef<HTMLInputElement>(null);
  const openSearchRef = useRef<HTMLButtonElement>(null);
  // Whether the search box has focus.
  const [boxFocused, setBoxFocused] = useState(false);
  // Try again on a list whose first page failed starts it anew.
  const [attempt, setAttempt] = useState(0);
  const { inBar, placed, put } = useTopBarSlot();
  const searching = search !== undefined;
  // Where the top bar has the box, it shows once its button is pressed,
  // and for a search's results.
  const [barOpen, setBarOpen] = useState(false);
  const barBox = searching || barOpen;
  const focusKey = listKey(place, account?.id);
  // The rows the list shows, and whether it has reached its end, for the
  // picking bar; picks follow them, so a row that leaves the list leaves
  // the picks, unless an action holds it until it is answered.
  const picking = usePicking(focusKey);
  const box = useSearchBox({
    place,
    account: account?.id,
    search,
    // A new search, or leaving one, ends picking first: the picks were the
    // list's, and Back then leaves the search rather than restoring the
    // words before.
    beforeMove: picking.end,
    onLeft: () => {
      if (inBar) {
        setBarOpen(false);
      } else {
        boxRef.current?.focus();
      }
    },
  });
  const counts = usePlaceCounts();
  const scope =
    search?.place?.length === 1
      ? isViewPlace(search.place[0])
        ? placeName[search.place[0]]
        : labelPath(counts, search.place[0]).at(-1)
      : !searching && place !== "inbox" && place !== "all"
        ? ownName
        : undefined;

  const [shown, setShown] = useState<{ rows: readonly Conversation[]; complete: boolean }>({
    rows: [],
    complete: false,
  });
  const onRows = useCallback(
    (rows: readonly Conversation[], complete: boolean) => setShown({ rows, complete }),
    [],
  );
  const { follow } = picking;
  useEffect(() => follow(shown.rows), [follow, shown.rows]);
  const picked = shown.rows.filter((row) => picking.ids.has(row.id));
  const anyPicked = picked.length > 0;
  // Picking takes the top bar from an open search box, which stays closed
  // once picking stops: opening again would take focus from the list.
  if (anyPicked && barOpen) setBarOpen(false);
  // A control of the page goes, e.g. Archive in the reading pane as the pane
  // closes, or the picking bar's: the list takes focus, on the row it was
  // last on or the one that took its place (React Aria's grid); with no row,
  // the place's heading, or a search's words that nothing matches; with the
  // list hidden on a phone, the conversation's.
  // NOTE: React Aria's list moves its focused row when that row goes, also
  // without focus, and a row drawn later takes focus as it mounts; its docs
  // say neither.
  const pageRef = useRef<HTMLDivElement>(null);
  const mainRef = useRef<HTMLElement>(null);
  // toList returns which of these takes focus now; null, when none can.
  const toList = () => {
    const grid = mainRef.current?.querySelector<HTMLElement>("[role=grid]");
    const titles = pageRef.current?.querySelectorAll<HTMLElement>("h2[tabindex]") ?? [];
    // A search's own heading is not on screen, and its box comes last: on a
    // phone, focus in it opens the keyboard, which covers the Undo bar.
    const homes = searching ? [...titles, boxRef.current] : [headingRef.current, ...titles];
    return [grid, ...homes].find(canHoldFocus) ?? null;
  };
  useFocusHome(pageRef, toList);
  // The top bar is drawn outside the page. Its search button becomes the
  // box and back, each taking focus from the other.
  const barRef = useRef<HTMLDivElement>(null);
  useFocusHome(barRef, () => boxRef.current ?? openSearchRef.current);
  // Each page focuses its heading when it opens (DESIGN.md "Focus"), but not
  // while picking, whose bar hides the heading: the row picked last keeps
  // focus, e.g. as a narrower window moves the bar to the top bar.
  useFocusOnOpen(
    headingRef,
    placed ? `${searching ? searchPlace : place} ${account?.id ?? ""}` : null,
    { unless: pane === "reader" || boxFocused || anyPicked },
  );
  // Closing a search opens its place, whose heading has just taken focus:
  // the search button takes it back.
  const closedSearch = useRef(false);
  useEffect(() => {
    if (searching || !closedSearch.current) return;
    closedSearch.current = false;
    openSearchRef.current?.focus();
  }, [searching]);
  // On a phone the open conversation has its own bar, so the place's
  // header leaves the top bar to the logo.
  const phone = useLayout() === "phone";
  const hidden = phone && pane === "reader";

  // In the top bar the box takes the bar's buttons' height, 32 px (44 px
  // on touch), so the bar keeps its height as it turns into the box.
  const searchBox = (dense: boolean) => (
    <SearchBox
      className={dense ? "h-8" : undefined}
      inputRef={boxRef}
      value={box.text}
      placeholder={searchPlaceholder(scope)}
      onChange={box.onChange}
      onEnter={box.onEnter}
      onLeave={box.onLeave}
      onFocusChange={setBoxFocused}
    />
  );
  // The picking bar, in the list header's place, or the top bar's.
  const pickingBar = (inTopBar: boolean) => (
    <PickingBar
      places={search ? searchPlaces(search) : [place]}
      focusKey={focusKey}
      account={account?.id}
      name={name}
      headingRef={headingRef}
      list={toList}
      picked={picked}
      loaded={shown.rows}
      complete={shown.complete}
      picking={picking}
      inTopBar={inTopBar}
    />
  );
  // The top bar: the picking bar while picking; the box once opened, with
  // a way back; else the place's header with the button that opens the
  // box.
  const barContent = anyPicked ? (
    pickingBar(true)
  ) : barBox ? (
    <BarSearch
      box={searchBox(true)}
      onClose={() => {
        if (searching) {
          closedSearch.current = true;
          box.onLeave();
        } else {
          setBarOpen(false);
        }
      }}
    />
  ) : (
    <PlaceHeader
      name={name}
      ownName={ownName}
      account={account}
      headingRef={headingRef}
      inTopBar
      searchButton={
        <TooltipTrigger>
          <Button
            ref={openSearchRef}
            variant="ghost"
            size="icon-sm"
            aria-label={openSearch}
            onPress={() => setBarOpen(true)}
          >
            <SearchIcon aria-hidden="true" />
          </Button>
          <Tooltip>{openSearch}</Tooltip>
        </TooltipTrigger>
      }
    />
  );

  const onFilters = (change: FilterChange) => {
    const { account: nextAccount, ...rest } = change;
    void navigate({
      to: "/mail/$place",
      params: { place: searchPlace },
      search: {
        ...search,
        ...rest,
        account: "account" in change ? nextAccount : account?.id,
      },
      replace: true,
    });
  };

  // The Undo bar docks at the bottom of the list, under the row the action
  // took away, and on a phone, which shows one pane at a time, under
  // whichever shows, as an action can keep the reader open there; it covers
  // neither.
  const undoBar = <UndoBar />;
  return (
    <div ref={pageRef} className="flex min-h-0 flex-1 flex-col">
      <MailPanes
        pane={pane}
        list={
          <main ref={mainRef} className="flex h-full flex-col" aria-labelledby="place-heading">
            {!hidden &&
              put(
                <div ref={barRef} className="contents">
                  {barContent}
                </div>,
              )}
            {!inBar && <div className="px-4 pt-3">{searchBox(false)}</div>}
            {search ? (
              <>
                {/* The results have no heading on screen: the box and the
                    sentence under it say what they are. While picking, the
                    bar keeps it, as it does a place's. */}
                {!anyPicked && (
                  <h1 ref={headingRef} id="place-heading" tabIndex={-1} className="sr-only">
                    {name}
                  </h1>
                )}
                <SearchResults
                  filters={search}
                  account={account?.id}
                  onChange={onFilters}
                  openId={openId}
                  focusKey={focusKey}
                  picking={picking}
                  // In the sentence's place, as a place's list puts it in
                  // its header's; a phone's is in the top bar.
                  bar={!inBar && pickingBar(false)}
                  onRows={onRows}
                />
              </>
            ) : (
              <>
                {!inBar &&
                  (anyPicked ? (
                    pickingBar(false)
                  ) : (
                    <PlaceHeader
                      name={name}
                      ownName={ownName}
                      account={account}
                      headingRef={headingRef}
                      inTopBar={false}
                    />
                  ))}
                <ConversationList
                  // A new place, account, or attempt is a new list: its own
                  // scroll position, "N new" count, and first load.
                  key={`${place} ${account?.id ?? ""} ${attempt}`}
                  place={place}
                  placeName={ownName}
                  account={account?.id}
                  openId={openId}
                  picking={picking}
                  onRows={onRows}
                  onRetry={() => setAttempt((n) => n + 1)}
                />
              </>
            )}
            {!phone && undoBar}
          </main>
        }
        reader={reader}
      />
      {phone && undoBar}
    </div>
  );
}

/**
 * BarSearch is the top bar turned into the search box: a way back, then box.
 */
function BarSearch({ box, onClose }: { box: ReactNode; onClose: () => void }): ReactElement {
  return (
    <>
      <TooltipTrigger>
        <Button variant="ghost" size="icon-sm" aria-label={closeSearch} onPress={onClose}>
          <ArrowLeftIcon aria-hidden="true" />
        </Button>
        <Tooltip>{closeSearch}</Tooltip>
      </TooltipTrigger>
      <div className="min-w-0 flex-1">{box}</div>
    </>
  );
}

/**
 * PlaceHeader is a place's heading, name, with the account the list is
 * filtered to and Check for new mail. inTopBar puts it in the top bar, with
 * ownName, a label's own name, in place of its path, and searchButton after
 * Check for new mail; else it heads the list.
 */
function PlaceHeader({
  name,
  ownName,
  account,
  headingRef,
  inTopBar,
  searchButton,
}: {
  name: string;
  ownName: string;
  account: PlaceAccount | undefined;
  headingRef: RefObject<HTMLHeadingElement | null>;
  inTopBar: boolean;
  searchButton?: ReactNode;
}): ReactElement {
  const content = (
    <>
      {/* The words share one baseline; the row is centred beside the
          buttons. */}
      <div className="flex min-w-0 items-baseline gap-2">
        <h1
          ref={headingRef}
          id="place-heading"
          tabIndex={-1}
          className="truncate text-lg font-semibold"
        >
          {/* The top bar has room for the own name, the part that tells a
              label from its parents. */}
          {inTopBar ? ownName : name}
        </h1>
        {account && (
          <AccountMark
            color={account.color}
            name={accountName(account)}
            className="text-sm text-muted-foreground"
          />
        )}
      </div>
      <span className="ml-auto flex shrink-0 items-center gap-1">
        <CheckMail accountId={account?.id} />
        {searchButton}
      </span>
    </>
  );
  if (inTopBar) return content;
  return <header className="flex items-center gap-3 border-b py-2 pr-2 pl-4">{content}</header>;
}
