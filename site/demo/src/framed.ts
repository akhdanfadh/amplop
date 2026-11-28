// In a frame, e.g. on the landing page, this module holds the app's own
// focus() and scrollIntoView() calls until the visitor reaches into the
// demo: a press or a key in it, or focus coming into its window from the
// page around it (Tab, or that page focusing the frame). Opened on its
// own, the demo is untouched. It runs on import, so import it before the
// app's modules.
//
// DESIGN: as a page opens, the app focuses its heading and scrolls the
// open conversation's row into view, and browsers carry both out of the
// frame: Chromium scrolls the outer page to a focused element, Firefox
// and WebKit to a scrolled one. A demo loading while the visitor reads
// the page around it would pull that page down and take the keyboard.
// The visitor's own clicks, Tab, and scrolling are not calls to these
// methods, so they work as ever. Each load holds again, e.g. after the
// landing page's Reset.

// The methods that move the page or its focus, by the kind of element
// that has them.
const held: [{ prototype: object }, string][] = [
  [HTMLElement, "focus"],
  [SVGElement, "focus"],
  [Element, "scrollIntoView"],
  // Chromium and WebKit only.
  [Element, "scrollIntoViewIfNeeded"],
];

// holdUntilReached replaces each held method with one that does nothing
// until the visitor reaches into the frame, then calls the original.
function holdUntilReached(): void {
  let reached = false;
  const reach = () => {
    reached = true;
  };
  for (const [kind, name] of held) {
    const original: unknown = Reflect.get(kind.prototype, name);
    if (typeof original !== "function") continue;
    Reflect.set(kind.prototype, name, function (this: unknown, ...args: unknown[]): unknown {
      return reached ? Reflect.apply(original, this, args) : undefined;
    });
  }
  addEventListener("pointerdown", reach, { capture: true, once: true });
  addEventListener("keydown", reach, { capture: true, once: true });
  // Focus does not bubble, so this hears the window's own focus, which
  // comes from outside the frame.
  addEventListener("focus", (event) => {
    if (event.target === window) reach();
  });
}

if (window.top !== window) holdUntilReached();
