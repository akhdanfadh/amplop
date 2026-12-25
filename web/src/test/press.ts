// Presses userEvent cannot make, through the browser's own protocol.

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
 * finger is up. It returns once the page hears that click
 * (https://chromedevtools.github.io/devtools-protocol/tot/Input/#method-dispatchTouchEvent).
 */
export async function tap(element: Element): Promise<void> {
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
  const touchPoints = [placeOf(element)];
  await cdp().send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints });
  await cdp().send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  await clicked;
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
