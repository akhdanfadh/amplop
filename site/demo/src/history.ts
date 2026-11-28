import { createMemoryHistory, type RouterHistory } from "@tanstack/react-router";

// framedHistory returns, in a frame, e.g. on the landing page, a history
// the app's router keeps in memory, starting at the frame's address.
// Opened on its own, or prerendered without a window, it returns
// undefined, so the router keeps its default.
//
// DESIGN: a frame's history entries join the page's, so the browser's
// Back would step through every page the visitor opened in the demo
// before it left the page around it. Replacing entries instead of adding
// them would not do: the app goes back itself, e.g. from a conversation
// to its list or out of the compose window on a phone, which would then
// take the outer page back. In memory, the app's own back works and the
// browser's leaves the page. The cost: the app's leave warning holds
// only inside the app, as only the browser's history asks before a page
// unloads; the demo's mail is gone on leaving anyway.
export function framedHistory(): RouterHistory | undefined {
  if (typeof window === "undefined" || window.top === window) return undefined;
  return createMemoryHistory({ initialEntries: [location.pathname + location.search + location.hash] });
}
