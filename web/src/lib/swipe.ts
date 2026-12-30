/**
 * How far a finger may move from where it went down and still press, in
 * pixels: as far as iOS lets a long press move by default
 * (https://developer.apple.com/documentation/uikit/uilongpressgesturerecognizer/allowablemovement).
 */
const pressMovePx = 10;

/**
 * How long a finger is down before React Aria takes it for a long press, in
 * milliseconds: useLongPress's default threshold
 * (https://react-aria.adobe.com/useLongPress).
 */
const longPressMs = 500;

/**
 * Press is a finger's or a pen's, whose click is still to come: where it
 * began, on what, with all around it, and whether it has moved too far.
 */
type Press = { x: number; y: number; on: readonly EventTarget[]; swiped: boolean };

/**
 * dropSwipes keeps a finger that moves across a control from pressing it,
 * e.g. Safari's swipe back begun on a row, also when it comes back to where it
 * began. It returns a function that stops it.
 *
 * NOTE: React Aria presses by itself what a finger held down gets no click
 * for: usePress makes one 80 ms after a touch that ends on the control it began
 * on, and useLongPress acts at longPressMs, e.g. to pick a row. Neither asks
 * how far the finger moved, and their docs do not say so (react-aria 3.54.0).
 * A click the browser sends is trusted, and counts: the browser knows its own
 * taps, and Safari takes one that moved 45 px sideways for a tap. Only on a
 * row, a finger that moved has no press left after longPressMs.
 * This can go once React Aria leaves out a finger that moved.
 */
export function dropSwipes(): () => void {
  const stopped = new AbortController();
  const listening = { capture: true, signal: stopped.signal };
  let press: Press | undefined;
  let longPressTimer: number | undefined;

  const onDown = (event: PointerEvent) => {
    // A second finger is no press of its own.
    if (!event.isPrimary) return;
    window.clearTimeout(longPressTimer);
    press = undefined;
    // The browser sends a click for every press of a mouse.
    if (event.pointerType === "mouse") return;
    press = { x: event.clientX, y: event.clientY, on: event.composedPath(), swiped: false };
    if (event.pointerType !== "touch" || !hasLongPress(event)) return;
    // Set before React Aria hears of the press, so it runs before its own, and
    // like that one it goes on once the finger is up, until the click.
    longPressTimer = window.setTimeout(() => {
      if (press?.swiped) endPress();
    }, longPressMs);
  };
  const onMove = (event: PointerEvent) => {
    if (!press || !event.isPrimary) return;
    const moved = Math.hypot(event.clientX - press.x, event.clientY - press.y);
    if (moved > pressMovePx) press.swiped = true;
  };
  // Their press comes as a click made by code too, e.g. Enter in a menu. Any
  // other key, e.g. Escape just after a swipe, leaves the swipe's click to drop.
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === "Enter" || event.key === " ") press = undefined;
  };
  const onClick = (event: MouseEvent) => {
    const drops =
      !event.isTrusted && press?.swiped && event.target && press.on.includes(event.target);
    press = undefined;
    if (!drops) return;
    event.preventDefault();
    event.stopPropagation();
    endPress();
  };
  // On the window, so before anything else on the page hears them.
  window.addEventListener("pointerdown", onDown, listening);
  window.addEventListener("pointermove", onMove, listening);
  // Safari may send a swipe back no move before the finger is up.
  window.addEventListener("pointerup", onMove, listening);
  window.addEventListener("keydown", onKeyDown, listening);
  window.addEventListener("click", onClick, listening);
  return () => stopped.abort();
}

/**
 * hasLongPress reports whether a finger held down where event is picks: only a
 * list's row that can be picked has a long press
 * (https://react-aria.adobe.com/GridList, "data-selection-mode"), and a button
 * on it, e.g. its star, takes the press for itself. A menu's choice has the
 * same mark and no long press.
 */
function hasLongPress({ target }: PointerEvent): boolean {
  if (!(target instanceof Element)) return false;
  const pressed = target.closest("button, [role=row][data-selection-mode]");
  return pressed !== null && !pressed.matches("button");
}

/**
 * endPress ends the press React Aria has under way, which it would else draw
 * as pressed until its click.
 *
 * NOTE: by a cancelled pointer, as the browser ends a press for a scroll, and
 * React Aria's own useLongPress every other press; that one made by code does
 * so is not in its docs.
 */
function endPress(): void {
  document.dispatchEvent(new PointerEvent("pointercancel"));
}
