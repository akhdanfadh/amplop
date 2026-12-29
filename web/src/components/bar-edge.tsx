import { useCallback, useState, type RefCallback } from "react";
import { pageSelector } from "@/lib/focus-home";

/**
 * barEdgeClass draws the lower edge of a bar that stays while amplop's own
 * content scrolls under it, once data-stuck is set (useStuck): a line, and a
 * fade 16 px high under it (DESIGN.md "Layout"). The bar is positioned, e.g.
 * sticky.
 */
export const barEdgeClass =
  "after:pointer-events-none after:absolute after:inset-x-0 after:top-full after:h-4 after:border-t after:border-border after:bg-linear-to-b after:from-background after:to-transparent not-data-stuck:after:hidden";

/**
 * useStuck returns whether a sticky bar has left the place it has at rest
 * because content scrolls under it. mark goes on an element 1 px high that
 * stands at that place and scrolls away.
 *
 * DESIGN: an observer, not a scroll-driven animation: once a page that was
 * scrolled comes to fit in one jump, e.g. as a list loses its rows, the
 * animation keeps its last state in every engine, so the line would stay.
 */
export function useStuck(): { mark: RefCallback<HTMLElement>; stuck: boolean } {
  const [stuck, setStuck] = useState(false);
  const mark = useCallback((element: HTMLElement) => {
    const observer = new IntersectionObserver(
      (entries) => {
        // On a busy page several changes come at once, the newest last.
        const entry = entries.at(-1);
        if (entry) setStuck(!entry.isIntersecting);
      },
      {
        // The frame's box, which scrolls the page (Frame): only a named root
        // takes a margin.
        root: element.closest(pageSelector),
        // What is below counts as in sight, so a jump from below the window to
        // above it is told too.
        rootMargin: "0px 0px 1000000px 0px",
      },
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return { mark, stuck };
}
