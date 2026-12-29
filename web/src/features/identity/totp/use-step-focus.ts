import { useEffect, useLayoutEffect, useRef } from "react";
import { arriveAt, hasGoneOn } from "@/lib/focus-home";

/**
 * useStepFocus starts the keyboard on what start returns as a step of the
 * setup, or of a replacement, shows: its heading or its one field. later says
 * that the page showed something before it: the step then comes when its answer
 * does, and leaves alone a member who went on elsewhere meanwhile, e.g. to the
 * sidebar.
 */
export function useStepFocus(
  start: () => HTMLElement | null | undefined,
  { later }: { later: boolean },
): void {
  const goneOn = useRef(false);
  // 1. Ask in a layout effect: a region's home that is a control, e.g. a
  // section's opener (SettingsSection), can take focus before the next effect.
  useLayoutEffect(() => {
    goneOn.current = later && hasGoneOn();
    // oxlint-disable-next-line react/exhaustive-deps -- once, as the step shows.
  }, []);
  // 2. Give focus in a plain effect, after the layout effect that starts the
  // setup card at its title (SignedOutPage), so the step has the last word.
  useEffect(() => {
    if (goneOn.current) return;
    arriveAt(start() ?? null);
    // oxlint-disable-next-line react/exhaustive-deps -- once, as the step shows.
  }, []);
}
