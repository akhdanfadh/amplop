import { createContext, useContext, useMemo, type ReactElement, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useSidebar } from "@/components/ui/sidebar";

/**
 * SlotState is what the frame gives the slot: shown says whether the
 * frame has a top bar, and box is the top bar's box for a page's own bar,
 * null until the top bar has drawn.
 */
type SlotState = { shown: boolean; box: HTMLElement | null };

const TopBarSlotContext = createContext<SlotState | null>(null);

/**
 * TopBarSlot is where a page's own bar goes, as useTopBarSlot gives it.
 */
type TopBarSlot = {
  /**
   * Whether the frame shows a top bar, e.g. on a phone.
   */
  inBar: boolean;
  /**
   * Whether the page's heading can be drawn now. In a top bar it waits
   * for the bar's box, which the frame has after its first draw, so the
   * heading is drawn once, in its place, and focused there.
   */
  placed: boolean;
  /**
   * put draws content in the top bar's box, or nothing until the box
   * exists or where the frame has no top bar.
   */
  put: (content: ReactNode) => ReactNode;
};

/**
 * useTopBarSlot returns where a page's own bar goes, e.g. a place's heading
 * and Check for new mail; outside a frame, or where the frame has no top
 * bar, the page shows them itself (DESIGN.md "Phones").
 */
export function useTopBarSlot(): TopBarSlot {
  const slot = useContext(TopBarSlotContext);
  const box = slot?.box ?? null;
  const inBar = slot?.shown ?? false;
  return {
    inBar,
    placed: !inBar || box !== null,
    put: (content) => (box ? createPortal(content, box) : null),
  };
}

/**
 * ProvideTopBarSlot gives children the top bar's box, box, and whether the
 * sidebar's layout has a top bar.
 */
export function ProvideTopBarSlot({
  box,
  children,
}: {
  box: HTMLElement | null;
  children: ReactNode;
}): ReactElement {
  const { isDrawer } = useSidebar();
  const slot = useMemo(() => ({ shown: isDrawer, box: isDrawer ? box : null }), [isDrawer, box]);
  return <TopBarSlotContext value={slot}>{children}</TopBarSlotContext>;
}
