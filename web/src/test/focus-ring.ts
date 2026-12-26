import { vi } from "vite-plus/test";

/**
 * ringUnlessTold makes the browser draw a ring round all that code focuses
 * unless focus()'s focusVisible is false, as Safari does after a click, where
 * Chromium draws none.
 */
export function ringUnlessTold(): void {
  const known = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "focus")!;
  vi.spyOn(HTMLElement.prototype, "focus").mockImplementation(function (
    this: HTMLElement,
    options?: FocusOptions,
  ) {
    const focusVisible = options?.focusVisible ?? true;
    Reflect.apply(known.value, this, [{ ...options, focusVisible }]);
  });
}

/**
 * ringAlways makes the browser one that does not know focus()'s focusVisible,
 * as Chrome before 145 and Safari before 18.4.
 */
export function ringAlways(): void {
  const known = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "focus")!;
  vi.spyOn(HTMLElement.prototype, "focus").mockImplementation(function (this: HTMLElement) {
    Reflect.apply(known.value, this, []);
  });
}

/**
 * focusRingCut returns what cuts the focus ring element shows, "the window"
 * or the opening tag of a box around it that cuts what overflows; "no ring"
 * when it shows none, and undefined when its ring is whole. The ring's edge
 * is element's box with the outline's width and offset.
 */
export function focusRingCut(element: Element): string | undefined {
  const { outlineStyle, outlineWidth, outlineOffset } = getComputedStyle(element);
  if (outlineStyle === "none") return "no ring";
  const reach = Number.parseFloat(outlineWidth) + Number.parseFloat(outlineOffset);
  const box = element.getBoundingClientRect();
  const beyond = (left: number, top: number, width: number, height: number) =>
    box.left - reach < left ||
    box.top - reach < top ||
    box.right + reach > left + width ||
    box.bottom + reach > top + height;

  if (beyond(0, 0, window.innerWidth, window.innerHeight)) return "the window";
  for (let around = element.parentElement; around; around = around.parentElement) {
    const { overflowX, overflowY, position } = getComputedStyle(around);
    const { left, top } = around.getBoundingClientRect();
    if (
      (overflowX !== "visible" || overflowY !== "visible") &&
      beyond(
        left + around.clientLeft,
        top + around.clientTop,
        around.clientWidth,
        around.clientHeight,
      )
    )
      return around.outerHTML.slice(0, around.outerHTML.indexOf(">") + 1);
    // What holds a fixed box does not cut it.
    if (position === "fixed") return undefined;
  }
  return undefined;
}
