/**
 * How near a second press must come to count as part of a double tap, or of
 * a double click on what acts as the pointer goes down.
 */
const quick = {
  // amplop's own choice, in milliseconds: as long as a double click may take
  // on Windows by default
  // (https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-setdoubleclicktime).
  ms: 500,
  // amplop's own choice, in pixels: half of a control's 44 for a finger
  // (DESIGN.md "Control height"), so a tap on the middle of the next control
  // counts.
  px: 22,
};

const repeatsMark = "data-takes-quick-repeats";
const hoverMark = "data-shown-on-hover";

/**
 * takesQuickRepeats goes on a control a member presses several times in a
 * row on purpose, e.g. the calendar's Next month: every press then counts.
 * It goes on the control itself, since it covers every control inside it.
 */
export const takesQuickRepeats = { [repeatsMark]: "" };

/**
 * shownOnHover goes on buttons that act on a click and that a pointer sees
 * only while it is over what they belong to, e.g. a row's actions, or on the
 * element around them. The second press of a double click never presses them,
 * not even after a first that only closed a menu: an open menu keeps hover
 * from the page, so the member could not see them. It does not hold a menu's
 * button, which acts as the pointer goes down; opening a menu changes
 * nothing.
 */
export const shownOnHover = { [hoverMark]: "" };

/**
 * Press is where a pointer went down, in the page's own pixels, when, in
 * milliseconds by the page's clock, and whether it was a mouse.
 */
type Press = { at: number; x: number; y: number; mouse: boolean };

/**
 * What is known of the presses so far. A member has one pointer for the page
 * and the messages' frames in it, so there is one of these for all of them.
 */
type Series = {
  /**
   * The press whose click is still to come.
   */
  down?: Press | undefined;
  /**
   * The press of the click last judged.
   */
  judged?: Press | undefined;
  /**
   * The last press that acted.
   */
  acted?: Press | undefined;
  /**
   * What the mouse went down on as the series began.
   */
  firstTarget?: EventTarget | null;
  /**
   * The browser's count of a click that starts a series: 1, or more just
   * after a click that only closed an overlay.
   */
  startCount: number;
  /**
   * Whether the click now on its way through the page is one to drop.
   */
  dropping: boolean;
};

let series: Series = { startCount: 1, dropping: false };

/**
 * closesOnOutsidePress is the shouldCloseOnInteractOutside of every overlay
 * that a press outside closes: false for a click that dropQuickRepeats
 * drops, so the second click of the double click that opened the overlay
 * leaves it open. A button that opens and closes an overlay goes in the
 * overlay's trigger component, e.g. PopoverTrigger: dropQuickRepeats knows
 * the button of an open overlay by what that component sets.
 */
export function closesOnOutsidePress(): boolean {
  return !series.dropping;
}

/**
 * dropQuickRepeats makes a double click or a double tap do once what its
 * first press was aimed at, on every control in the page that acts on a
 * click: the second press does nothing, whatever the first put under the
 * pointer, e.g. the next row, a dialog's confirming button, or a message
 * (dropQuickRepeatsIn). After a first that only closed an overlay, the second
 * acts, except on what shownOnHover marks. Every press of a control marked
 * with takesQuickRepeats counts, and so does every press by keyboard. It
 * returns a function that stops it.
 *
 * DESIGN: the browser counts a mouse's clicks (`event.detail`) at the speed
 * the member set in their system, or, in Chromium on some systems, at half a
 * second. For a finger or a pen its count does not serve, so the time and
 * the place decide: Firefox and WebKit, an iPhone's engine, can count both
 * taps of a double tap as a first one, and Android counts two taps up to
 * 100 px apart, e.g. on two rows, as one double tap (DOUBLE_TAP_SLOP in its
 * ViewConfiguration.java).
 * The time and the place decide for a mouse too where a control acts as the
 * pointer goes down, before any count (onPointerDown).
 *
 * In the app React listens on the document, so a capture handler
 * (`onClickCapture`) still hears a dropped click; `onClick` and `onPress`
 * do not.
 */
export function dropQuickRepeats(): () => void {
  series = { startCount: 1, dropping: false };
  return dropQuickRepeatsIn(document);
}

/**
 * dropQuickRepeatsIn is dropQuickRepeats for page, a document in a frame,
 * e.g. a message's body, whose presses the page around it does not hear: a
 * double click that begins outside the frame opens no link in it, unless its
 * first press only closed an overlay, and one on a link opens it once.
 */
export function dropQuickRepeatsIn(page: Document): () => void {
  const stopped = new AbortController();
  const listening = { capture: true, signal: stopped.signal };
  page.addEventListener("pointerdown", onPointerDown, listening);
  page.addEventListener("pointercancel", onPointerCancel, listening);
  page.addEventListener("mousedown", onMouseDown, listening);
  page.addEventListener("keydown", onKeyDown, listening);
  page.addEventListener("click", judge, listening);
  // NOTE: the click is let through or stopped one node below the document,
  // not on it, because React Aria listens there, which its docs do not say.
  // usePress presses the control itself 80 ms after the pointer goes up
  // unless it hears the click, and an open overlay takes the click as a press
  // outside unless closesOnOutsidePress, asked then, says no. The one that
  // closes stops the click there, so `pass` never hears it. `judge` runs
  // before the overlay asks, since an overlay listens only once it is open.
  page.documentElement.addEventListener("click", pass, listening);
  return () => stopped.abort();
}

/**
 * onPointerDown notes the press, and stops a second one on what acts as the
 * pointer goes down, before any count: a menu's button, and, while rows are
 * picked, a row pressed with Ctrl or Cmd, which picks or unpicks it.
 */
function onPointerDown(event: PointerEvent): void {
  const down = pressOf(event);
  series.down = down;
  const actsNow = event.ctrlKey || event.metaKey || closest(event, "[aria-haspopup]") !== null;
  if (!actsNow || !isQuickRepeat(series.acted, down)) return;
  // A mouse's series lasts while the presses follow each other, as its count
  // does; a tap is timed from the one that acted.
  if (down.mouse) series.acted = down;
  event.stopPropagation();
}

/**
 * onPointerCancel forgets a touch that ends with no click: one that turned
 * into a scroll, or a swipe whose press dropSwipes ended.
 */
function onPointerCancel(): void {
  series.down = undefined;
}

/**
 * onKeyDown forgets the last press that acted, so what acts as the pointer
 * goes down does so at once after a key, e.g. a menu's button after Escape.
 */
function onKeyDown(event: KeyboardEvent): void {
  // A held key repeats by itself, e.g. Ctrl under two clicks.
  if (event.repeat) return;
  series.acted = undefined;
}

/**
 * onMouseDown keeps the second press of a double click from selecting a word
 * that the first put there, e.g. in a dialog's title. A double click on the
 * same text selects a word as ever.
 */
function onMouseDown(event: MouseEvent): void {
  // Android counts a quick tap on the next control as a second one, and that
  // control must still get focus.
  if (!series.down?.mouse) return;
  if (event.detail <= series.startCount) series.firstTarget = event.target;
  else if (event.target !== series.firstTarget) event.preventDefault();
}

/**
 * judge decides whether to drop the click, before anything hears it.
 */
function judge(event: MouseEvent): void {
  const { down, acted, startCount } = series;
  const repeats = down && !down.mouse ? isQuickRepeat(acted, down) : event.detail > startCount;
  const unseen =
    startCount > 1 && event.detail === startCount && closest(event, `[${hoverMark}]`) !== null;
  series.dropping = unseen || (repeats && !closest(event, `[${repeatsMark}]`));
  series.judged = down;
  series.down = undefined;
  if (series.dropping) return;
  // Until `pass` hears the click, take it for one that only closes an
  // overlay. On that overlay's own button the press has acted, so the next
  // may be a repeat; anywhere else it has not, so the next is a first.
  const onButton = down && isOnOpenButton(down);
  series.startCount = onButton ? 1 : event.detail + 1;
  series.acted = onButton ? down : undefined;
}

/**
 * pass drops the click or lets it through, once React Aria has heard it.
 */
function pass(event: MouseEvent): void {
  if (series.dropping) {
    series.dropping = false;
    event.preventDefault();
    event.stopPropagation();
    return;
  }
  series.startCount = 1;
  series.acted = series.judged;
}

/**
 * pressOf returns event's Press. A frame has pixels and a clock of its own.
 */
function pressOf(event: PointerEvent): Press {
  const press = {
    at: event.timeStamp,
    x: event.clientX,
    y: event.clientY,
    mouse: event.pointerType === "mouse",
  };
  // This page's own press stays as it is, also where the page is itself in a
  // frame, as the demo is on the landing page.
  if (!event.view || event.view === window) return press;

  const frame = event.view.frameElement?.getBoundingClientRect();
  press.x += frame?.x ?? 0;
  press.y += frame?.y ?? 0;
  // NOTE: not by timeOrigin: in Chromium and Firefox a frame made after the
  // machine slept can have one that is ahead of the page's by that sleep
  // (Performance::TimeOrigin in Firefox's Performance.cpp).
  press.at += performance.now() - event.view.performance.now();
  return press;
}

/**
 * isOnOpenButton reports whether press began on the button of an open
 * overlay. It looks by place, since a layer covers the page while one is
 * open.
 */
function isOnOpenButton({ x, y }: Press): boolean {
  // NOTE: React Aria draws such a button pressed, and no other while its
  // overlay is open, which its docs do not say.
  return [...document.querySelectorAll("[data-pressed]")].some((button) => {
    const box = button.getBoundingClientRect();
    return x >= box.left && x <= box.right && y >= box.top && y <= box.bottom;
  });
}

/**
 * closest returns the element selector names that event is in. None in a
 * frame, whose elements are of its own window: a message can't mark itself.
 */
function closest(event: Event, selector: string): Element | null {
  return event.target instanceof Element ? event.target.closest(selector) : null;
}

/**
 * isQuickRepeat reports whether next is the second press of a double press
 * that first began, by the time and the place.
 */
function isQuickRepeat(first: Press | undefined, next: Press): boolean {
  if (!first) return false;
  return next.at - first.at < quick.ms && Math.hypot(next.x - first.x, next.y - first.y) < quick.px;
}
