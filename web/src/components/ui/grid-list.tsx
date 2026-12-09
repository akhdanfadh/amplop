import { useMemo } from "react";
import { cn } from "@/lib/cn";
import {
  GridList as AriaGridList,
  GridListHeader as AriaGridListHeader,
  GridListItem as AriaGridListItem,
  GridListSection,
  GridListLoadMoreItem as AriaGridListLoadMoreItem,
  ListLayout,
  Virtualizer,
  type GridListItemProps as AriaGridListItemProps,
  type GridListLoadMoreItemProps,
  type GridListProps as AriaGridListProps,
} from "react-aria-components";

/**
 * GridList is the message list: React Aria's GridList inside its
 * Virtualizer, so only the rows on screen are drawn, each rowSize pixels
 * tall, in its own scrolling box; a section's heading, if the list has
 * sections, is headingSize pixels tall. Rows navigate through their href.
 * Props go to React Aria's GridList.
 *
 * DESIGN: type-to-find is off: a row's text is a whole conversation, and
 * letter keys are left for app keyboard shortcuts. Selection toggles, so a
 * click opens a row until rows are picked
 * (https://react-aria.adobe.com/selection#selection-behavior).
 */
function GridList<T extends object>({
  rowSize,
  headingSize,
  className,
  ...props
}: Omit<AriaGridListProps<T>, "className" | "disallowTypeAhead" | "selectionBehavior"> & {
  rowSize: number;
  headingSize?: number;
  className?: string;
}) {
  // One object while the sizes stay: a new one has the Virtualizer lay the
  // list out again.
  const layoutOptions = useMemo(
    () => ({ rowSize, loaderSize: rowSize, headingSize }),
    [rowSize, headingSize],
  );
  return (
    <Virtualizer layout={ListLayout} layoutOptions={layoutOptions}>
      <AriaGridList
        data-slot="grid-list"
        disallowTypeAhead
        selectionBehavior="toggle"
        // contain: scrolling past the end never moves the page, nor starts
        // a phone browser's own pull-to-refresh. No pull-to-refresh of the
        // app's own either: Check for new mail is one tap in the top bar,
        // and the gesture needs touch handling over the Virtualizer's box
        // that only a real phone can check.
        // scroll-pb: a focused row stops above a toast (toast.tsx).
        className={cn(
          "h-full scroll-pb-(--toast-space) overflow-auto overscroll-y-contain outline-none",
          className,
        )}
        {...props}
      />
    </Virtualizer>
  );
}

/**
 * GridListItem is one row: href opens it; hovered, it has the accent
 * surface; current, the row the page shows, e.g. the open conversation,
 * the selection surface, hovered or not, and aria-current="page"; focused
 * by the keyboard, the ring inside its edge, which the list's box would
 * clip outside.
 *
 * DESIGN: React Aria passes no aria-current through, so the row's own div
 * adds it, through the render prop React Aria documents for that.
 */
function GridListItem<T extends object>({
  className,
  current = false,
  ...props
}: Omit<AriaGridListItemProps<T>, "className" | "render"> & {
  className?: string;
  current?: boolean;
}) {
  return (
    <AriaGridListItem
      data-slot="grid-list-item"
      render={(domProps) => <div {...domProps} aria-current={current ? "page" : undefined} />}
      className={cn(
        "relative flex cursor-default items-stretch transition-colors outline-none select-none aria-[current=page]:bg-selection data-focus-visible:focus-ring-inset data-hovered:not-aria-[current=page]:bg-accent",
        className,
      )}
      {...props}
    />
  );
}

/**
 * GridListLoadMore asks for more rows, by onLoadMore, as the member
 * scrolls near the end, and shows children while isLoading, centred in a
 * row's height.
 */
function GridListLoadMore({ className, ...props }: GridListLoadMoreItemProps) {
  return (
    <AriaGridListLoadMoreItem
      data-slot="grid-list-load-more"
      // h-full: the layout gives it a row's height (loaderSize), and its
      // children centre in all of it rather than sit against the row above.
      className={cn("flex h-full items-center", className)}
      {...props}
    />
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
 * GridListEnd closes a list that has nothing more to load with children,
 * e.g. where the copied mail ends, 12 px under the last row.
 *
 * DESIGN: it is React Aria's load-more row, shown: the only row a
 * virtualized GridList draws that is not an item, so the keyboard skips
 * it, it adds nothing to the row count, and it scrolls with the rows.
 */
function GridListEnd({ className, children }: { className?: string; children: string }) {
  return (
    <AriaGridListLoadMoreItem
      data-slot="grid-list-end"
      isLoading
      // Its words start at the top of the row's height the layout gives it
      // (loaderSize), so two or three lines fit in any width.
      className={cn("px-4 pt-3 text-sm text-muted-foreground", className)}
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
