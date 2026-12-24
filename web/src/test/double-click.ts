import { vi } from "vite-plus/test";
import { userEvent } from "vite-plus/test/browser/context";

/**
 * dblClickPlaceOf double clicks where element is, on whatever covers it,
 * e.g. an open menu's layer, with modifiers held. For the rest of the
 * running test every event carries one time, so the two clicks are quick on
 * a slow machine too.
 */
export async function dblClickPlaceOf(
  element: Element,
  modifiers: "ControlOrMeta"[] = [],
): Promise<void> {
  vi.spyOn(Event.prototype, "timeStamp", "get").mockReturnValue(1000);
  await userEvent.dblClick(document.documentElement, {
    position: middleOf(element),
    force: true,
    modifiers,
  });
}

/**
 * middleOf returns the middle of element, in the page's pixels.
 */
export function middleOf(element: Element): { x: number; y: number } {
  const box = element.getBoundingClientRect();
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
}
