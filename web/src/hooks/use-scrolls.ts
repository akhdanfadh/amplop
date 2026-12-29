import { useCallback, useState, type RefCallback } from "react";

/**
 * useScrolls returns ref, for a box that scrolls, and whether that box is
 * taller inside than out, asked again as the box, a child of it, or its list
 * of children changes. Until its first box is measured it says that the box
 * scrolls. The box's content must stand in child elements that grow with it:
 * bare text, or what overflows a child of a set height, is not seen.
 */
export function useScrolls(): { ref: RefCallback<HTMLElement>; scrolls: boolean } {
  // true, so that a box keeps its fade until it is measured to fit.
  const [scrolls, setScrolls] = useState(true);

  // Kept the same between renders: React would take a new one off the box and
  // on again each time.
  const ref = useCallback((box: HTMLElement) => {
    const resized = new ResizeObserver(() => setScrolls(box.scrollHeight > box.clientHeight));
    const watchChildren = () => {
      for (const child of box.children) resized.observe(child);
    };
    const changed = new MutationObserver(watchChildren);

    resized.observe(box);
    watchChildren();
    changed.observe(box, { childList: true });
    return () => {
      changed.disconnect();
      resized.disconnect();
    };
  }, []);

  return { ref, scrolls };
}
