import { useSyncExternalStore } from "react";

/**
 * VisibleArea is the part of the window an on-screen keyboard leaves in
 * sight: how far down the window it starts, and its height, in CSS pixels.
 */
type VisibleArea = { top: number; height: number };

/**
 * readHeight returns the visible area's height, or 0 while nothing covers
 * the window. A pinch zoom shrinks the browser's number, so scale takes the
 * zoom out again.
 */
function readHeight(): number {
  const viewport = window.visualViewport;
  if (!viewport) return 0;
  const height = Math.round(viewport.height * viewport.scale);
  // 1 px less is a rounded fraction, not a keyboard.
  return height < document.documentElement.clientHeight - 1 ? height : 0;
}

/**
 * readTop returns how far the browser has moved the visible area down, as
 * Safari does to show a field. Zoomed in, that is the member looking round
 * the page, which nothing follows.
 */
function readTop(): number {
  const viewport = window.visualViewport;
  return viewport && viewport.scale === 1 ? Math.round(viewport.offsetTop) : 0;
}

/**
 * watchViewport calls onChange when the visible area changes, and returns
 * the function that stops it.
 */
function watchViewport(onChange: () => void): () => void {
  const viewport = window.visualViewport;
  viewport?.addEventListener("resize", onChange);
  viewport?.addEventListener("scroll", onChange);
  return () => {
    viewport?.removeEventListener("resize", onChange);
    viewport?.removeEventListener("scroll", onChange);
  };
}

/**
 * useVisibleArea returns the visible area while an on-screen keyboard
 * covers the rest of the window, else null.
 *
 * DESIGN: by default a phone's keyboard covers the window's end and makes
 * only the visual viewport shorter (https://drafts.csswg.org/css-viewport/#interactive-widget-section),
 * so an element fixed to the window's edges stays behind it.
 */
export function useVisibleArea(): VisibleArea | null {
  const height = useSyncExternalStore(watchViewport, readHeight);
  const top = useSyncExternalStore(watchViewport, readTop);
  return height === 0 ? null : { top, height };
}
