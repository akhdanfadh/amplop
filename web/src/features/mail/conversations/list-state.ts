import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefCallback } from "react";
import type { Conversation } from "./mail-data";
import { rowHeight } from "./row";

/**
 * How long the pointer or focus rests on a row before its conversation is
 * read ahead: long enough that sweeping over rows reads none of them.
 */
const restMs = 100;

/**
 * useRowSize returns size, a row's height in pixels, which follows the
 * browser's text size even when the member changes it while the list is
 * open, and probe, the ref for an element 1 rem square, whose size changes
 * with it.
 *
 * DESIGN: a ref callback, so the size is watched from whenever the probe
 * is drawn: the Outbox draws a placeholder first, without it, and an effect
 * run once at mount would find nothing to watch.
 */
export function useRowSize(): { size: number; probe: RefCallback<HTMLElement> } {
  const [size, setSize] = useState(rowHeight);
  const probe = useCallback((element: HTMLElement | null) => {
    if (!element) return undefined;
    // It reports once on observe too, for a size changed while the probe
    // was not drawn.
    const observer = new ResizeObserver(() => setSize(rowHeight()));
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return { size, probe };
}

/**
 * useRestIntent returns rest, which runs read with a row's ID once the
 * pointer or focus has rested on it for 100 ms, and leave, which cancels a
 * read not yet run.
 */
export function useRestIntent(read: (id: string) => void): {
  rest: (id: string) => void;
  leave: () => void;
} {
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const readRef = useRef(read);
  useLayoutEffect(() => {
    readRef.current = read;
  });
  const leave = useCallback(() => clearTimeout(timer.current), []);
  const rest = useCallback((id: string) => {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => readRef.current(id), restMs);
  }, []);
  useEffect(() => leave, [leave]);
  return { rest, leave };
}

/**
 * keptRow returns the index in now of the row to keep first on screen: the
 * first of from, or, once that one has left, the next that stays; undefined
 * when none does.
 */
export function keptRow(
  from: readonly { id: string }[],
  now: readonly { id: string }[],
): number | undefined {
  const at = new Map(now.map((row, index) => [row.id, index]));
  const stays = from.find((row) => at.has(row.id));
  return stays && at.get(stays.id);
}

/**
 * isWhereLeft reports whether a box left at the scrollTop at has not been
 * scrolled since: it is still there, or at the end of a list that got too short
 * for that, where the browser stops it.
 */
export function isWhereLeft(
  {
    scrollTop,
    scrollHeight,
    clientHeight,
  }: Pick<HTMLElement, "scrollTop" | "scrollHeight" | "clientHeight">,
  at: number,
): boolean {
  // Less than 1 px off is the same place: scrollHeight and clientHeight are
  // whole numbers, and scrollTop is not
  // (https://drafts.csswg.org/cssom-view/#extension-to-the-element-interface).
  return Math.abs(scrollTop - Math.min(at, scrollHeight - clientHeight)) < 1;
}

/**
 * ScrollPlace is where the member scrolled to: the rows from the first on
 * screen down, the share of that row above the box's edge, a little below 0
 * when the box stopped up to 1 px before it, and the scrollTop the box then
 * had, or that keeping the place gave it.
 */
type ScrollPlace = { from: readonly { id: string }[]; cut: number; at: number };

/**
 * The list's top, where no row is kept: new mail shows.
 */
const listTop: ScrollPlace = { from: [], cut: 0, at: 0 };

/**
 * useKeepPlace keeps the first row on screen where it is when rows change
 * above it while the member is scrolled down, e.g. a conversation above
 * moving to the top with a reply, or leaving the list. When that row leaves
 * too, the next one that stays takes its place, until it comes back, e.g. by
 * Undo, or the member scrolls to another row. It returns ref, for the
 * scrolling box, and onFocusCapture, for an element around it. Another box
 * starts at its top.
 *
 * DESIGN: rows are placed by the Virtualizer at fixed offsets, so the
 * browser's own scroll anchoring cannot help; the box is scrolled to keep
 * the row.
 *
 * NOTE: it rests on the Virtualizer leaving a scroll position it did not set
 * as it is, which React Aria's docs do not say
 * (https://react-aria.adobe.com/Virtualizer). "keeps the first row in place
 * when one above it moves to the top" in list.browser.test.tsx fails if that
 * changes.
 */
export function useKeepPlace(
  rows: readonly Conversation[],
  rowSize: number,
): { ref: RefCallback<HTMLElement>; onFocusCapture: () => void } {
  const box = useRef<HTMLElement | null>(null);
  const drawn = useRef({ rows, rowSize });
  const scrollPlace = useRef(listTop);
  // Whether the box is still to be scrolled to its place (keep).
  const due = useRef(false);

  // Notes where the member scrolled to, by the rows drawn.
  const note = useCallback(() => {
    // A list hidden by an open conversation says nothing of its place.
    if (!box.current?.clientHeight) return;
    const { scrollTop } = box.current;
    // Also when the list got too short to scroll: the member is at its top, and
    // rows that come back, e.g. by Undo, leave the list there.
    if (scrollTop <= 0) {
      scrollPlace.current = listTop;
      return;
    }
    const { from, at } = scrollPlace.current;
    // Not scrolled by the member. A window made taller at the end of a list that
    // got shorter reads the same, so the list can move by as much once it is
    // longer.
    if (isWhereLeft(box.current, at)) return;
    const above = scrollTop / drawn.current.rowSize;
    // 1 px of a row or less does not count as on screen: where a row's height
    // is no whole number, the browser can stop the box that close before the
    // next row's edge.
    const first = Math.floor((scrollTop + 1) / drawn.current.rowSize);
    // Still at the row that took the place, e.g. as it took focus: the one
    // that left can come back.
    const same = keptRow(from, drawn.current.rows) === first;
    scrollPlace.current = {
      from: same ? from : drawn.current.rows.slice(first),
      cut: above - first,
      at: scrollTop,
    };
  }, []);

  // Scrolls the box to the place noted, once for each keep, and sends the
  // scroll event itself. A hidden box cannot scroll: it is kept as it shows
  // again.
  const scrollToPlace = useCallback(() => {
    if (!due.current) return;
    due.current = false;
    const { from, cut } = scrollPlace.current;
    const index = keptRow(from, drawn.current.rows);
    if (!box.current?.clientHeight || index === undefined) return;
    const top = (index + cut) * drawn.current.rowSize;
    const { scrollTop } = box.current;
    // Only when it moves: setting scrollTop ends a smooth scroll under way
    // (https://drafts.csswg.org/cssom-view/#perform-a-scroll).
    if (Math.abs(scrollTop - top) >= 1) box.current.scrollTop = top;
    // While the first row itself stays, the rows are known anew, e.g. with a
    // page that came below.
    const known = drawn.current.rows[index].id === from[0].id;
    scrollPlace.current = {
      from: known ? drawn.current.rows.slice(index) : from,
      cut,
      at: box.current.scrollTop,
    };
    // NOTE: the browser sends this scroll's event only with the next frame. Until
    // then React Aria acts on the place its last event gave it (from its source,
    // not its docs; tested in list-state.browser.test.tsx): it scrolls a list that
    // takes focus back there (useSelectableCollection.ts), and a list too short
    // for that place to its end (Virtualizer.ts, relayout), e.g. one that shows
    // again as the window gets wider. So the event is sent here. Not when nothing
    // moved, as at the end of a list too short for the place: rows take no
    // pointer for 300 ms after an event.
    if (box.current.scrollTop !== scrollTop) box.current.dispatchEvent(new Event("scroll"));
  }, []);

  // Has the box scrolled to its place as soon as React is done, before the next
  // paint, or as the list takes focus, when that is first.
  //
  // Not in the effect that calls this: React Aria renders as it hears the event,
  // which React refuses there
  // (https://react.dev/reference/react-dom/flushSync#im-getting-an-error-flushsync-was-called-from-inside-a-lifecycle-method).
  //
  // NOTE: by then React Aria has given a list that got longer its new height
  // (seen, not in its docs). Before that, the browser would stop the scroll at
  // the old end. The test on a row that comes back at the list's very end fails
  // once that changes.
  const keep = useCallback(() => {
    due.current = true;
    queueMicrotask(scrollToPlace);
  }, [scrollToPlace]);

  useLayoutEffect(() => {
    // 1. Note a scroll whose event is still to come, e.g. End's, by the rows it
    // was made in: a scroll moves the box at once and sends its event later
    // (https://drafts.csswg.org/cssom-view/#scrolling-events).
    note();
    // 2. Take the new rows, which the list is then scrolled by.
    drawn.current = { rows, rowSize };
    keep();
  }, [rows, rowSize, note, keep]);

  const ref = useCallback(
    (element: HTMLElement | null) => {
      box.current = element;
      if (!element) return undefined;
      // Another box starts at its top, also when no row changed with it, e.g.
      // when "1 new conversation" brought none.
      scrollPlace.current = listTop;
      element.addEventListener("scroll", note);
      // A hidden list could not be scrolled: it is as it shows again. Its scroll
      // is not noted then, since nobody made it: the browser stops a list that
      // got shorter meanwhile at its new end. An observer runs before the next
      // paint (https://www.w3.org/TR/resize-observer/#html-event-loop).
      //
      // Any other change of size does nothing: a list too short for its place,
      // which a lower window lets scroll further, goes on to it only with the
      // next change of rows.
      let hidden = false;
      const observer = new ResizeObserver(() => {
        const shown = element.clientHeight > 0;
        if (shown && hidden) keep();
        hidden = !shown;
      });
      observer.observe(element);
      return () => {
        element.removeEventListener("scroll", note);
        observer.disconnect();
      };
    },
    [keep, note],
  );

  // Focus can come before the microtask, and React Aria then scrolls its row
  // into view, which scrollToPlace would undo: so the box is scrolled first.
  return { ref, onFocusCapture: scrollToPlace };
}
