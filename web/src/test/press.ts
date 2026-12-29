// Presses userEvent cannot make: through the browser's own protocol, and made
// up, event by event.

import { onTestFinished } from "vite-plus/test";
import { cdp } from "vite-plus/test/browser/context";
import { middleOf } from "./double-click";

/**
 * placeOf returns the middle of element as the protocol counts it: from the
 * corner of the page around the frame the test runs in, which Vitest may draw
 * smaller than its own size.
 */
function placeOf(element: Element): { x: number; y: number } {
  const { x, y } = middleOf(element);
  const frame = window.frameElement?.getBoundingClientRect();
  const scale = frame ? frame.width / window.innerWidth : 1;
  return { x: (frame?.left ?? 0) + x * scale, y: (frame?.top ?? 0) + y * scale };
}

/**
 * tap taps the middle of element, which must be in the window, with a finger,
 * whose press gives focus later than a mouse's: with the click, after the
 * finger is up. The finger moves movedPx to the right in between. It returns
 * once the page hears that click
 * (https://chromedevtools.github.io/devtools-protocol/tot/Input/#method-dispatchTouchEvent).
 */
export async function tap(element: Element, movedPx = 0): Promise<void> {
  const clicked = new Promise<void>((resolve) => {
    const heard = (event: Event) => {
      // React Aria clicks a button itself when no click follows the touch.
      if (!event.isTrusted) return;
      window.removeEventListener("click", heard, true);
      resolve();
    };
    window.addEventListener("click", heard, true);
  });
  // NOTE: not Input.synthesizeTapGesture: after it, Chromium on Linux sends the
  // page no click, unlike after a finger's tap.
  const { x, y } = placeOf(element);
  const touchPoints = [{ x, y }];
  await cdp().send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints });
  if (movedPx > 0) {
    const moved = [{ x: x + movedPx, y }];
    await cdp().send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: moved });
  }
  await cdp().send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  await clicked;
}

/**
 * fingerEvent returns one event of a made-up finger, x px from the window's
 * left edge, for a press the browser would send no click after, or one held at
 * a time a test chooses. init changes it, e.g. to a pen's or a second finger's.
 */
export function fingerEvent(
  type: "pointerdown" | "pointermove" | "pointerup",
  x: number,
  init: PointerEventInit = {},
): PointerEvent {
  return new PointerEvent(type, {
    bubbles: true,
    pointerId: 2,
    isPrimary: true,
    pointerType: "touch",
    // A finger's: React Aria takes a point for a screen reader's press.
    width: 20,
    height: 20,
    clientX: x,
    ...init,
  });
}

/**
 * rightPress presses the right mouse button on the middle of element. The
 * page hears of its release only after the test, as when the browser's own
 * menu opens at the press and keeps it
 * (https://chromedevtools.github.io/devtools-protocol/tot/Input/#method-dispatchMouseEvent).
 */
export async function rightPress(element: Element): Promise<void> {
  const event = { ...placeOf(element), button: "right", clickCount: 1 } as const;
  onTestFinished(async () => {
    await cdp().send("Input.dispatchMouseEvent", { type: "mouseReleased", ...event });
  });
  await cdp().send("Input.dispatchMouseEvent", { type: "mousePressed", ...event });
}
