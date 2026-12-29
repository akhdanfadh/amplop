import {
  useCallback,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
} from "react";
import { useNavigate, useRouter } from "@tanstack/react-router";
import type { Key, Selection } from "react-aria-components";
import { isReading, type AppHref } from "./places";
import type { Picks } from "./row";

/**
 * Picking is the conversations picked in one list, by ID, and what
 * changes them: pick replaces them, and an empty set stops picking;
 * follow unpicks those no longer among rows, the list's, and picks none that
 * comes back, e.g. by Undo or as its action failed: only the member picks.
 */
export type Picking = {
  ids: ReadonlySet<Key>;
  pick: (ids: ReadonlySet<Key>) => void;
  follow: (rows: readonly { id: string }[]) => void;
};

const none: ReadonlySet<Key> = new Set();

/**
 * usePicking returns the picked conversations of the list key, none when
 * the list changes.
 *
 * DESIGN: neither the address nor the history holds them: both say where the
 * member is, and picking is a passing state there. So Back goes to the page
 * before, as it always does, except on Android, where it stops picking first
 * (PickingBar).
 */
export function usePicking(key: string): Picking {
  const [picked, setPicked] = useState<{ key: string; ids: ReadonlySet<Key> }>({
    key,
    ids: none,
  });
  // A new list starts with none picked: what another list had must not
  // come back on returning to it.
  if (picked.key !== key) setPicked({ key, ids: none });
  const ids = picked.key === key ? picked.ids : none;
  // The picked IDs as last set, ahead of the next draw, so changes made
  // together build on each other.
  const latest = useRef(ids);
  useLayoutEffect(() => {
    latest.current = ids;
  }, [ids]);

  const pick = useCallback(
    (next: ReadonlySet<Key>) => {
      latest.current = next;
      setPicked({ key, ids: next });
    },
    [key],
  );

  const follow = useCallback(
    (rows: readonly { id: string }[]) => {
      const listed = new Set<Key>(rows.map((row) => row.id));
      const kept = [...latest.current].filter((id) => listed.has(id));
      // The same set stays while none left: its anchor, where a Shift range
      // starts, lives on it.
      if (kept.length !== latest.current.size) pick(new Set(kept));
    },
    [pick],
  );
  return useMemo(() => ({ ids, pick, follow }), [ids, pick, follow]);
}

/**
 * PickingGrid is what a list that picks spreads on its grid (gridProps),
 * on the box around it (boxProps), and its rows' PickingContext (picks).
 */
export type PickingGrid = {
  gridProps: {
    selectionMode: "multiple";
    selectedKeys: ReadonlySet<Key>;
    onSelectionChange: (keys: Selection) => void;
  };
  boxProps: {
    onPointerDownCapture: (event: PointerEvent) => void;
    onKeyDownCapture: (event: KeyboardEvent) => void;
  };
  picks: Picks;
};

/**
 * usePickingGrid returns the PickingGrid of a list whose rows, its loaded
 * ones, picking holds: a mouse press on a row's text, without Shift, Ctrl,
 * or Cmd, and Enter open the row even while rows are picked, at hrefOf's
 * address, replacing the open conversation's entry while one is open
 * (isReading); a press on the row's box, Space, Shift ranges, and a touch
 * tap while picking pick; Ctrl or Cmd+A picks every row loaded.
 *
 * DESIGN: React Aria picks on any press once a row is picked, so the box
 * notes where each press began, and a press it took as picking opens the
 * row instead.
 */
export function usePickingGrid({
  picking,
  rows,
  hrefOf,
}: {
  picking: Picking;
  rows: readonly { id: string }[];
  hrefOf: (id: string) => AppHref | undefined;
}): PickingGrid {
  const navigate = useNavigate();
  const router = useRouter();
  // Where the last press on the list began.
  const press = useRef<{ mouse: boolean; text: boolean; id: string | undefined }>(undefined);
  const anyPicked = picking.ids.size > 0;
  const open = (id: string) => {
    const href = hrefOf(id);
    if (!href) return;
    const replace = isReading(router);
    void navigate({
      ...href,
      replace,
      state: (left) => ({ fromList: !replace || left.fromList === true }),
    });
  };
  return {
    gridProps: {
      selectionMode: "multiple",
      selectedKeys: picking.ids,
      onSelectionChange: (keys) => {
        const pressed = press.current;
        press.current = undefined;
        if (pressed?.mouse && pressed.text && pressed.id !== undefined && anyPicked) {
          open(pressed.id);
          return;
        }
        // Ctrl or Cmd+A picks every row loaded, as fixed IDs. Any other
        // set is kept as React Aria gives it: its anchor, where a Shift
        // range starts, lives on it.
        picking.pick(keys === "all" ? new Set(rows.map((row) => row.id)) : keys);
      },
    },
    boxProps: {
      onPointerDownCapture: (event) => {
        const target = event.target instanceof Element ? event.target : null;
        const plain = !event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey;
        press.current = {
          mouse: event.pointerType === "mouse",
          text: plain && target?.closest("[data-slot=pick-box]") === null,
          id:
            target?.closest("[data-conversation]")?.getAttribute("data-conversation") ?? undefined,
        };
      },
      onKeyDownCapture: (event) => {
        press.current = undefined;
        const plain = !event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey;
        const id =
          event.target instanceof HTMLElement
            ? event.target.getAttribute("data-conversation")
            : null;
        if (event.key !== "Enter" || !plain || !anyPicked || id === null) return;
        // Only the row itself: Enter on its star presses the star.
        event.preventDefault();
        event.stopPropagation();
        open(id);
      },
    },
    picks: anyPicked ? "picking" : "ready",
  };
}
