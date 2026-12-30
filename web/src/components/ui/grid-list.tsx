import {
  createContext,
  useCallback,
  useContext,
  useLayoutEffect,
  useMemo,
  useState,
  type ComponentProps,
  type Ref,
} from "react";
import { useKeyboard } from "react-aria/useKeyboard";
import { useObjectRef } from "react-aria/useObjectRef";
import { cn } from "@/lib/cn";
import {
  GridList as AriaGridList,
  GridListHeader as AriaGridListHeader,
  GridListItem as AriaGridListItem,
  GridListSection,
  GridListLoadMoreItem as AriaGridListLoadMoreItem,
  ListLayout,
  Rect,
  Virtualizer,
  type LayoutInfo,
  type GridListItemRenderProps,
  type GridListItemProps as AriaGridListItemProps,
  type Key,
  type GridListLoadMoreItemProps,
  type GridListProps as AriaGridListProps,
} from "react-aria-components";

/**
 * AskedRow is a list's askedRow and onAskedRow, for its rows.
 */
const AskedRow = createContext<{ row?: Key; onMoved?: () => void }>({});

/**
 * CurrentRow is a list's currentRow, for its rows.
 */
const CurrentRow = createContext<Key | undefined>(undefined);

/**
 * EndSize takes the height a list's GridListEnd needs, in pixels.
 */
const EndSize = createContext<(size: number) => void>(() => {});

/**
 * AskWithin is how far from its very end a list asks for more rows, in heights
 * of its box.
 */
const AskWithin = createContext(1);

/**
 * EveryRowLayout is React Aria's ListLayout with a place for every row, drawn
 * or not.
 *
 * NOTE: a workaround, seen on react-aria 3.54.0
 * (https://github.com/adobe/react-spectrum/issues/10129). ListLayout gives a
 * place only to the rows near the window, and End, Home, or a page key can
 * then move focus to a row without one: it is never drawn, and the next press
 * does nothing. React Aria's docs describe no layout of one's own;
 * layoutIfNeeded is a protected method from its types. A place is arithmetic,
 * so even 2,000 rows cost no time a member notices. It can go, for ListLayout
 * itself, once the tests of "the list's first and last row" pass without it.
 */
class EveryRowLayout<T> extends ListLayout<T> {
  override getVisibleLayoutInfos(rect: Rect): LayoutInfo[] {
    this.layoutIfNeeded(new Rect(rect.x, 0, rect.width, Infinity));
    return super.getVisibleLayoutInfos(rect);
  }
}

/**
 * GridList is the message list: React Aria's GridList inside its
 * Virtualizer, so only the rows on screen are drawn, each rowSize pixels
 * tall, in its own scrolling box; a section's heading, if the list has
 * sections, is headingSize pixels tall. Rows navigate through their href.
 * currentRow is the row the page shows, e.g. the open conversation's
 * (GridListItem).
 * askedRow is the row the list's keyboard moves to, drawn or not, e.g. the
 * one that took an archived row's place; onAskedRow runs once it has. The
 * row then takes focus, unless a control outside the list has it: the list
 * takes focus by itself when nothing has it, or only an element with
 * tabIndex -1 does, e.g. the place's heading. A control keeps focus, and the
 * row gets it when the list next does. ref is the scrolling box. Props go to
 * React Aria's GridList.
 *
 * DESIGN: only the rows on screen are drawn, though a list drawn whole is
 * one the browser keeps in place by itself: React Aria draws every row again
 * on each change of its list, so with 2,000 rows loaded every press then
 * takes seconds (measured in December 2026,
 * https://github.com/akhdanfadh/amplop/issues/51#issuecomment-8160671084).
 *
 * Type-to-find is off: a row's text is a whole conversation, and
 * letter keys are left for app keyboard shortcuts. Selection toggles, so a
 * click opens a row until rows are picked
 * (https://react-aria.adobe.com/selection#selection-behavior).
 */
function GridList<T extends object>({
  rowSize,
  headingSize,
  currentRow,
  askedRow,
  onAskedRow,
  className,
  ref,
  ...props
}: Omit<AriaGridListProps<T>, "className" | "disallowTypeAhead" | "selectionBehavior"> & {
  rowSize: number;
  headingSize?: number;
  currentRow?: Key;
  askedRow?: Key;
  onAskedRow?: () => void;
  className?: string;
  ref?: Ref<HTMLDivElement>;
}) {
  // What stands after the rows is a row tall, or as tall as the line that ends
  // the list needs, which only the line itself can say, once drawn. What stands
  // there while more rows load keeps that height, so a list at its end does not
  // move.
  const [endSize, setEndSize] = useState(0);
  const loaderSize = Math.max(rowSize, endSize);
  // One object while the sizes stay: a new one has the Virtualizer lay the
  // list out again.
  const layoutOptions = useMemo(
    // gap and padding are ListLayout's own defaults, set because
    // useKeepPlace counts on a row standing at its index times rowSize.
    () => ({ rowSize, loaderSize, headingSize, gap: 0, padding: 0 }),
    [rowSize, loaderSize, headingSize],
  );
  const grid = useObjectRef(ref);
  // The list starts to ask for more rows one height of its box before its end.
  // In a box too low for the last row and what stands after it together, it
  // asks as that row comes in sight: End goes to the row's top, and no further.
  const [askWithin, setAskWithin] = useState(1);
  useLayoutEffect(() => {
    const box = grid.current;
    if (!box) return undefined;
    const observer = new ResizeObserver(() => {
      // A list hidden by an open conversation has no height.
      if (box.clientHeight > 0) {
        setAskWithin(Math.max(1, (rowSize + loaderSize) / box.clientHeight));
      }
    });
    observer.observe(box);
    return () => observer.disconnect();
  }, [grid, rowSize, loaderSize]);
  // Arrow Down on the last row scrolls to the rest of the line that ends the
  // list, as the browser would: a low window does not show both whole. Arrow Up
  // on the first row scrolls back, e.g. in a list of one row.
  // NOTE: from React Aria's source (useSelectableCollection), not in its docs:
  // its list handles these keys while there is a row to go to, and lets them
  // through to the element around it otherwise.
  const { keyboardProps } = useKeyboard({
    shortcuts: {
      ArrowDown: () => grid.current?.scrollBy({ top: rowSize }),
      ArrowUp: () => grid.current?.scrollBy({ top: -rowSize }),
    },
    allowRepeats: true,
  });
  const asked = useMemo(
    () => ({
      row: askedRow,
      onMoved: () => {
        onAskedRow?.();
        // A list whose rows came late, e.g. on a slow connection, takes focus
        // from what stood in for it, which only code focuses, e.g. the
        // place's heading, or from the page's body, whose tabIndex is -1 too;
        // a control the member went to meanwhile keeps it. Every row drawn
        // runs this, and after the first one focus is in the list.
        const active = document.activeElement;
        if (!(active instanceof HTMLElement) || grid.current?.contains(active)) return;
        if (active.tabIndex === -1) grid.current?.focus();
      },
    }),
    [askedRow, onAskedRow, grid],
  );
  return (
    <AskedRow value={asked}>
      <CurrentRow value={currentRow}>
        <EndSize value={setEndSize}>
          <AskWithin value={askWithin}>
            <Virtualizer layout={EveryRowLayout} layoutOptions={layoutOptions}>
              <div role="presentation" className="contents" {...keyboardProps}>
                <AriaGridList
                  ref={grid}
                  data-slot="grid-list"
                  disallowTypeAhead
                  selectionBehavior="toggle"
                  // contain: scrolling past the end never moves the page, nor starts
                  // a phone browser's own pull-to-refresh. No pull-to-refresh of the
                  // app's own either: Check for new mail is one tap in the top bar,
                  // and the gesture needs touch handling over the Virtualizer's box
                  // that only a real phone can check.
                  className={cn(
                    "h-full overflow-auto overscroll-y-contain outline-none",
                    className,
                  )}
                  // Keys move only between rows. This room keeps the next row in
                  // sight on the way down, and shows what focus never reaches: the
                  // list's end, and the heading above a section's first row. Below,
                  // it is no more than the row leaves of the box: more would cut the
                  // row in a box too low for both.
                  // NOTE: from React Aria's source (scrollIntoView.ts), not explained in
                  // its docs: it reads the room above by itself, but not a min(). The
                  // room below is left by the browser's own scrollIntoView, which it
                  // calls next.
                  style={{
                    scrollPaddingTop: headingSize,
                    scrollPaddingBottom: `min(${loaderSize}px, 100% - ${rowSize}px)`,
                  }}
                  {...props}
                />
              </div>
            </Virtualizer>
          </AskWithin>
        </EndSize>
      </CurrentRow>
    </AskedRow>
  );
}

/**
 * GridListItem is one row: href opens it; hovered, it has the accent
 * surface; the list's currentRow, the selection surface, hovered or not,
 * and aria-current="page"; focused by the keyboard, the ring inside its
 * edge, which the list's box would clip outside.
 *
 * DESIGN: React Aria passes no aria-current through, so the row's own div
 * adds it, through the render prop React Aria documents for that.
 */
function GridListItem<T extends object>({
  id,
  className,
  ...props
}: Omit<AriaGridListItemProps<T>, "id" | "className" | "render"> & {
  id: Key;
  className?: string;
}) {
  return (
    <AriaGridListItem
      id={id}
      data-slot="grid-list-item"
      render={(domProps, { state }) => <Row {...domProps} rowKey={id} state={state} />}
      className={cn(
        "relative flex cursor-default items-stretch transition-colors outline-none select-none aria-[current=page]:bg-selection data-focus-visible:focus-ring-inset data-hovered:not-aria-[current=page]:bg-accent",
        className,
      )}
      {...props}
    />
  );
}

/**
 * Row is a GridListItem's own div. Any row drawn moves the list's keyboard
 * to askedRow: a list hidden while a conversation shows, as on a phone,
 * takes focus before its rows are drawn again.
 *
 * NOTE: that a list keeps a focused key set while it has no focus is from
 * React Aria's source; its docs do not say it.
 */
function Row({
  rowKey,
  state,
  ...props
}: ComponentProps<"div"> & {
  rowKey: Key;
  state: GridListItemRenderProps["state"];
}) {
  const current = useContext(CurrentRow) === rowKey;
  const { row, onMoved } = useContext(AskedRow);
  useLayoutEffect(() => {
    // A row that just came back, e.g. as its star does, reaches the list's own
    // rows a draw later: until then the list would move on to the one beside it.
    if (row === undefined || !state.collection.getItem(row)) return;
    state.selectionManager.setFocusedKey(row);
    onMoved?.();
  }, [state, row, onMoved]);
  return <div {...props} aria-current={current ? "page" : undefined} />;
}

/**
 * GridListLoadMore asks for more rows, by onLoadMore, as the member
 * scrolls near the end, and shows children while isLoading, centred in the
 * height the list gives what stands after its rows.
 *
 * DESIGN: two of React Aria's load-more rows, since it asks by a mark at the top
 * of the row that has onLoadMore, once that is in the box or near below it, and
 * never while it is above. The first row keeps the height. The second has none,
 * so its mark stands at the list's very end. With one row for both, a box lower
 * than the row has the mark above it at the list's end, and nothing more loads.
 */
function GridListLoadMore({
  className,
  isLoading,
  children,
  onLoadMore,
  ...props
}: Omit<GridListLoadMoreItemProps, "scrollOffset">) {
  const askWithin = useContext(AskWithin);
  return (
    <>
      <AriaGridListLoadMoreItem
        data-slot="grid-list-load-more"
        // h-full: the layout gives it loaderSize, a row's height or more, and its
        // children centre in all of it rather than sit against the row above.
        className={cn("flex h-full items-center", className)}
        {...props}
        // Always, since the layout gives it no height otherwise, and a list at its
        // end would move as the line there gives way to more rows.
        isLoading
      >
        {/* NOTE: from React Aria's source, not in its docs: with no children it
            draws no row, so a screen reader meets none before the loading
            starts. */}
        {isLoading && children}
      </AriaGridListLoadMoreItem>
      {/* NOTE: from React Aria's source, not in its docs: a row that is not
          loading has no height, stands after the one above, and is drawn
          wherever the list is scrolled. */}
      <AriaGridListLoadMoreItem onLoadMore={onLoadMore} scrollOffset={askWithin} />
    </>
  );
}

/**
 * GridListSectionHeader names the rows of the GridListSection it opens: a
 * muted band, the sidebar's surface, with the name in small text from the
 * rows' edge, as tall as the list's headingSize. React Aria names the
 * section by it, and arrow keys pass it by, from row to row.
 *
 * DESIGN: the one section header, so every list with sections looks alike.
 */
function GridListSectionHeader({ children }: { children: string }) {
  return (
    <AriaGridListHeader
      data-slot="grid-list-section-header"
      className="flex h-full items-center bg-muted px-4 text-xs font-medium"
    >
      {children}
    </AriaGridListHeader>
  );
}

/**
 * GridListEnd closes a list that loads nothing more for now with children,
 * e.g. where the copied mail ends, or why older rows wait, 12 px under the last
 * row.
 *
 * DESIGN: it is React Aria's load-more row, shown: the only row a
 * virtualized GridList draws that is not an item, so the keyboard skips
 * it, it adds nothing to the row count, and it scrolls with the rows.
 */
function GridListEnd({ className, children }: { className?: string; children: string }) {
  const onSize = useContext(EndSize);
  const line = useCallback(
    (element: HTMLDivElement | null) => {
      if (!element) return undefined;
      const observer = new ResizeObserver(() => {
        // A list hidden by an open conversation keeps the height it had.
        if (element.offsetHeight > 0) onSize(element.offsetHeight);
      });
      observer.observe(element);
      return () => observer.disconnect();
    },
    [onSize],
  );
  return (
    <AriaGridListLoadMoreItem
      ref={line}
      data-slot="grid-list-end"
      isLoading
      className={cn("px-4 py-3 text-sm text-muted-foreground", className)}
    >
      {children}
    </AriaGridListLoadMoreItem>
  );
}

export {
  GridList,
  GridListEnd,
  GridListItem,
  GridListLoadMore,
  GridListSection,
  GridListSectionHeader,
};
