import { useEffect, useEffectEvent } from "react";

/**
 * useAndroidBack makes Android's Back, the button or the swipe from an edge,
 * run close while isOpen, in place of leaving the page. Of several things open,
 * one over the other, it closes the one opened last, or of two drawn at once the
 * outer one, as React runs a child's effects first; and none under it when that
 * one refuses, e.g. while it sends. place "bottom" is for what lies under
 * all else and can show again while something is open over it, e.g. picked rows
 * as a phone is turned: it would else count as opened last. Any other Back,
 * e.g. an iPhone's swipe or the browser's button, sends no close request and
 * moves as always; so does Android's in a browser without CloseWatcher, e.g.
 * Chrome before 126.
 *
 * DESIGN: Android's Back closes what is open before it leaves, e.g. ends a
 * selection (https://developer.android.com/develop/ui/views/components/menus,
 * "Use the contextual action mode"), and CloseWatcher is the browser's way to
 * hear it
 * (https://html.spec.whatwg.org/multipage/interaction.html#close-requests-and-close-watchers).
 * Escape is a close request too, but one that doesn't say so, and it would close
 * this also where a tooltip, a dialog that is sending, or the compose window
 * has the key. So Escape stays with who hears the key: React Aria, and
 * usePageEscape.
 */
export function useAndroidBack(
  isOpen: boolean,
  close: () => void,
  place: "top" | "bottom" = "top",
): void {
  const onBack = useEffectEvent(close);
  useEffect(() => {
    if (!isOpen || !("CloseWatcher" in window)) return undefined;
    const layer = { close: () => onBack() };
    if (layers.length === 0) startWatching();
    if (place === "top") layers.push(layer);
    else layers.unshift(layer);
    return () => {
      layers.splice(layers.indexOf(layer), 1);
      if (layers.length === 0) stopWatching();
    };
  }, [isOpen, place]);
}

/**
 * hearBackInFrames has useAndroidBack also hear Back while focus is in a frame
 * of the page, e.g. a message's body: the browser asks only the document that
 * has focus. Call it once a frame shows its document. Nothing stops it: a frame
 * that has gone is no longer among the page's.
 */
export function hearBackInFrames(): void {
  // Else watch comes to it, once something is open or an Escape is over.
  if (watchers.length > 0) watch();
}

/**
 * layers are the open things of the whole page, the topmost at the end.
 *
 * DESIGN: they share one watcher in each document, not one each. After several
 * Backs with no other press in between, the browser closes several watchers of
 * a document at once
 * (https://html.spec.whatwg.org/multipage/interaction.html#close-watcher-manager),
 * so a layer would go while the one over it stays.
 */
const layers: { close: () => void }[] = [];

/**
 * What hears Back now, one for the page and one for each frame. Empty while
 * nothing is open, and while an Escape is on its way.
 */
let watchers: CloseWatcher[] = [];
let watchTimer: number | undefined;

function startWatching(): void {
  // Once the key being pressed is over: were it an Escape, it would else close
  // the layer.
  watchTimer = window.setTimeout(watch);
}

function stopWatching(): void {
  window.clearTimeout(watchTimer);
  for (const watcher of watchers) watcher.destroy();
  watchers = [];
}

/**
 * watch makes every watcher anew, in the page and in what its frames show now.
 *
 * DESIGN: it asks the page for its frames each time and keeps none of them. A
 * frame can go, or show another page, at any moment, and what was kept of the
 * old one then differs by browser: its window is the other page's, which can
 * refuse any use of it, and in Firefox its document gives that window too.
 */
function watch(): void {
  stopWatching();
  watchIn(window);
  for (const frame of document.querySelectorAll("iframe")) {
    // None where the frame shows a page that is refused to this one.
    const view = frame.contentDocument?.defaultView;
    if (view) watchIn(view);
  }
}

function watchIn(view: Window & typeof globalThis): void {
  // The page around a frame hears no key pressed in it. It stays: adding it
  // again changes nothing, and it does nothing while nothing is open.
  view.addEventListener("keydown", sitOutEscape, { capture: true });
  const watcher = new view.CloseWatcher();
  watchers.push(watcher);
  watcher.addEventListener("close", () => {
    // It hears one Back only, and more can be open, or close can refuse.
    watch();
    layers.at(-1)?.close();
  });
}

/**
 * sitOutEscape leaves the browser no watcher to close on Escape: it asks for one
 * once every listener has heard the key.
 */
function sitOutEscape(event: KeyboardEvent): void {
  // It is heard also while nothing is open.
  if (event.key !== "Escape" || layers.length === 0) return;
  stopWatching();
  startWatching();
}
