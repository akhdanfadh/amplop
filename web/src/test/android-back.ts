import { vi } from "vite-plus/test";

/**
 * androidBack returns what presses Android's Back, and says whether something
 * open took it: the browser goes to the page before only when nothing did. Call
 * it before the page draws. Focus is in view, the page's window or a frame's, as
 * the browser asks only the document that has focus.
 *
 * It asks every close watcher that is open, the latest first, as a browser does
 * after several Backs with no other press in between, with requestClose,
 * which "acts as if a close request was sent"
 * (https://html.spec.whatwg.org/multipage/interaction.html#the-closewatcher-interface):
 * a desktop browser has no Back that sends one.
 */
export function androidBack(view: Window & typeof globalThis = window): () => boolean {
  const watchers: CloseWatcher[] = [];
  const noted = class extends view.CloseWatcher {
    constructor() {
      super();
      watchers.unshift(this);
    }
  };
  if (view === window) vi.stubGlobal("CloseWatcher", noted);
  // A frame's window goes with the frame, so nothing puts its own back.
  else view.CloseWatcher = noted;
  // A copy: a watcher can be made again as it closes.
  return () => [...watchers].map(askToClose).includes(true);
}

/**
 * askToClose asks watcher to close, and reports whether it did.
 */
function askToClose(watcher: CloseWatcher): boolean {
  let closed = false;
  watcher.addEventListener("close", () => (closed = true), { once: true });
  watcher.requestClose();
  return closed;
}
