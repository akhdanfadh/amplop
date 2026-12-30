import { useLayoutEffect, useRef, type RefObject } from "react";

// Where focus goes when the member didn't move it there. One watcher, at the
// end of this file, serves four cases:
//
// - a control that has focus goes: to the home around it (useFocusHome)
// - a page opens in the frame: to the page's home (arriveIn, by useArrival)
// - a title or a field opens, e.g. an error's or a conversation's title: to it
//   (arriveAt)
// - a dialog's change starts by itself: to the button that says what runs
//   (arriveAt)
//
// All four give it with giveFocus, which says whether a ring shows and asks
// nothing else.

/**
 * Held is a control that took focus, with the elements it sat in then, itself
 * first: a control that has gone no longer tells. layer is the one of them
 * that is its layer, see useFocusHome, and shown the one the member sees it by,
 * see shownBy.
 */
type Held = {
  control: HTMLElement;
  shown: Element;
  within: readonly Element[];
  layer: Element | undefined;
};

type Home = () => HTMLElement | null;

/**
 * Scrolling says whether what takes focus stays where it is, also out of sight.
 */
type Scrolling = Pick<FocusOptions, "preventScroll">;

/**
 * The box a frame's pages open in (Frame).
 */
export const pageSelector = "[data-slot=page]";

/**
 * What has focus of its own beside the page (useFocusHome): what stays open
 * there, e.g. the compose window or a toast, and what hides the page for a
 * moment (useCovered).
 */
const besideSelector = "[data-layer]";

/**
 * Each region's home, and whether the page stays as it takes focus. A region
 * that has gone keeps its own while a control that sat in it is held, so what
 * replaced the region can still take focus.
 */
const homes = new WeakMap<Element, { home: Home } & Scrolling>();

/**
 * The control that last took focus in each layer (see useFocusHome), the
 * latest first. So the control after a layer's own is the one focus came from,
 * e.g. what opened a dialog.
 *
 * NOTE: React Aria gives focus back a frame after an overlay closes, and
 * only while nothing has it (react-aria FocusScope, useRestoreFocus), which
 * its docs do not say; this is sooner, so React Aria then does nothing.
 */
let held: readonly Held[] = [];

/**
 * What shows each held control that is out of sight, e.g. as the member
 * scrolled on to read. One that has gone stays here as it last was.
 */
const outOfSight = new WeakSet<Element>();

/**
 * What showed each held control that has gone, with the elements around it that
 * stayed, the nearest first, and where the content of each stood in the window
 * then.
 */
const wentAt = new WeakMap<Element, readonly { around: Element; top: number }[]>();

/**
 * sight keeps outOfSight and wentAt for what shows the held controls. It counts
 * every box that scrolls around it
 * (https://www.w3.org/TR/intersection-observer/#calculate-intersection-rect-algo),
 * and tells a frame late, so a control that goes in the frame it leaves sight
 * counts as in sight. The build renders the page's shell without a browser.
 */
const sight =
  typeof document === "undefined"
    ? undefined
    : new IntersectionObserver((entries) => {
        for (const { target, isIntersecting } of entries) {
          if (isIntersecting) {
            outOfSight.delete(target);
            wentAt.delete(target);
          } else if (target.checkVisibility()) outOfSight.add(target);
          // One that has gone is not in sight either, wherever it was. It is told
          // of again as focus moves on, but only the first time says where it was.
          else if (!wentAt.has(target)) {
            const within = held.find(({ shown }) => shown === target)?.within ?? [];
            const stayed = within.filter((element) => element.checkVisibility());
            wentAt.set(
              target,
              stayed.map((element) => ({ around: element, top: contentTop(element) })),
            );
          }
        }
      });

/**
 * contentTop returns where element's content starts in the window, which moves
 * as element scrolls, or a box around it.
 */
function contentTop(element: Element): number {
  return element.getBoundingClientRect().top - element.scrollTop;
}

/**
 * hasReadOn reports whether the member scrolled away from the control that shown
 * showed: before it went, or since, e.g. while they were in a toast. The page
 * can also have moved by itself since; it then stays where it is, too.
 */
function hasReadOn(shown: Element): boolean {
  if (outOfSight.has(shown)) return true;
  // What stood around it can have gone since, too.
  const place = wentAt.get(shown)?.find(({ around: element }) => element.checkVisibility());
  return place !== undefined && contentTop(place.around) !== place.top;
}

/**
 * The disabled control that is to get focus back once it is enabled; null
 * while none is.
 */
let waiting: HTMLElement | null = null;

/**
 * letGo says that the member let go of the latest held control: focus left it
 * for nothing while it was still there. It is then not lost when it goes, unless
 * it goes with a layer that covered the page.
 */
let letGo = false;

/**
 * The region whose home takes focus once it can (arriveIn).
 */
let arriving: HTMLElement | undefined;

/**
 * The title under a cover that takes focus once the page shows again (arriveAt).
 */
let opened: { title: HTMLElement; options: Scrolling | undefined } | undefined;

/**
 * The region whose home took focus, as a page opened or a control went, and
 * that home, while another can still take its place, e.g. a list whose rows
 * are loading.
 */
let standingIn: { region: Element; home: HTMLElement } | undefined;

/**
 * What the member last pressed: undefined on a page nobody has pressed
 * anything on.
 */
let pressed: "key" | "pointer" | undefined;

/**
 * canHoldFocus reports whether element can have focus: it is in the page,
 * shown, not disabled, and not inert. The page's body, where focus falls when
 * its control goes, does not count. It does not tell whether element takes
 * focus at all: a heading or a box does only with a tabIndex.
 */
export function canHoldFocus(element: Element | null | undefined): element is HTMLElement {
  return (
    element instanceof HTMLElement &&
    element !== document.body &&
    !element.matches(":disabled") &&
    !element.closest("[inert]") &&
    // Also false once element has left the page: it then has no box.
    element.checkVisibility()
  );
}

/**
 * isPageHidden reports whether the whole page is hidden by visibility, dialogs
 * and toasts included (useCovered). Nothing in it can take focus then, and the
 * browser has taken it from what had it, which gets it back after.
 */
function isPageHidden(): boolean {
  return !document.body.checkVisibility({ visibilityProperty: true });
}

/**
 * focusHolder returns the control that has focus, or, while the page is hidden,
 * the one that gets it back; null while there is none.
 */
export function focusHolder(): HTMLElement | null {
  // What the cover itself draws may have focus meanwhile, and is not hidden.
  const holder = isPageHidden()
    ? held.find(({ control }) => !control.checkVisibility({ visibilityProperty: true }))?.control
    : document.activeElement;
  return canHoldFocus(holder) ? holder : null;
}

/**
 * nothingHasFocus reports whether no control has focus: what had it has gone,
 * or only the page's box has it, where a page starts before any press
 * (arriveIn). A step that takes another's place asks hasGoneOn instead: a title
 * that has focus does not hold it back.
 */
export function nothingHasFocus(): boolean {
  return focusHolder()?.matches(pageSelector) ?? true;
}

/**
 * hasGoneOn reports whether the member went on to a control: one that Tab goes
 * to has focus. It is false while focus is on a place to read from, e.g. the
 * title a page started at, which takes no Tab (tabIndex -1). Ask it in a layout
 * effect: a region's home that is a control can take focus right after it
 * (useFocusHome), and would count.
 */
export function hasGoneOn(): boolean {
  return (focusHolder()?.tabIndex ?? -1) >= 0;
}

/**
 * isBesidePage reports whether focus is on a control of what stays open beside
 * the page (besideSelector), e.g. in the compose window. A link does not count:
 * the member asked for the page it opened.
 */
export function isBesidePage(): boolean {
  const holder = focusHolder();
  return holder?.closest(besideSelector) != null && !holder.matches("a[href]");
}

/**
 * isTextField reports whether the member types in element: an input that is no
 * checkbox or radio button, a text area, or text edited in place, e.g. a part of
 * a date.
 */
function isTextField(element: HTMLElement): boolean {
  return (
    element.isContentEditable ||
    element.matches("input:not([type=checkbox], [type=radio]), textarea")
  );
}

/**
 * isInTextField reports whether focus is in a field the member types in, e.g.
 * the search box.
 */
function isInTextField(): boolean {
  const holder = focusHolder();
  return holder !== null && isTextField(holder);
}

/**
 * untouched reports whether the member has pressed nothing yet, so that code
 * gives focus to nothing that would draw a ring.
 */
export function untouched(): boolean {
  return pressed === undefined;
}

/**
 * giveFocus focuses element now, whatever has focus, with a ring only where the
 * member's last press was a key. Before any press the browser says whether one
 * shows, unless opening: what opens then has none. A text field always shows
 * that it has focus.
 *
 * It is for what takes the place of a control that went, as RoutePending does.
 * What opens calls arriveAt, which leaves alone a member who types meanwhile.
 */
export function giveFocus(
  element: HTMLElement,
  { preventScroll, opening = false }: Scrolling & { opening?: boolean } = {},
): void {
  // Left to itself, Safari draws a ring after a click too, and every browser
  // shows a text field's focus.
  const leftToBrowser = isTextField(element) || (untouched() && !opening);
  element.focus(
    leftToBrowser ? { preventScroll } : { preventScroll, focusVisible: pressed === "key" },
  );
}

/**
 * useFocusHome gives focus to what home returns, region itself by default,
 * when the control holding focus inside region goes: it is removed, hidden,
 * or made inert. What home returns must take focus: a heading or a box, region
 * included, needs tabIndex -1. Call the hook in the component that draws
 * region, so it runs as region appears.
 *
 * Of regions inside each other, the innermost whose home can hold focus takes
 * it. Where none can, focus goes back to where it was before it entered the
 * control's layer, e.g. to what opened a dialog; if that has gone too, to the
 * regions around it, and so on, and last to the open page's home, without a
 * scroll. The page is a layer, and so is what React Aria draws over it, e.g. a
 * menu or a dialog. Any other part that focus goes to and comes back from is one
 * too: what lies beside the page while it stays in use, e.g. the toasts, or
 * hides it for a moment (useCovered). It needs the attribute data-layer.
 *
 * home is also asked once region has gone, if the control went with it: its
 * refs are null then, and anything else it reads is the last render's.
 *
 * A control that is disabled but still shown has not gone: it gets focus back
 * once it is enabled, unless the member went elsewhere meanwhile. A control
 * this gives focus back to never scrolls the page; React Aria, which is sooner
 * there, scrolls to one as the last toast closes, unless the pointer was used
 * last. A home does, into view, unless the member had scrolled away from the
 * control that went: they then read something else, which stays where it is. A
 * React Aria list still brings its focused row into sight itself, inside the
 * list. preventScroll leaves the page where it is all the same, also as the next
 * home takes focus from one that stood in while region loaded: for a home that
 * is in sight, at least in part, whenever its control is, e.g. the row the
 * control sat in. As a page opens, its own home comes into view whatever
 * preventScroll says (arriveIn).
 */
export function useFocusHome(
  region: RefObject<HTMLElement | null>,
  home: Home = () => region.current,
  { preventScroll }: Scrolling = {},
): void {
  const latest = useRef(home);
  // On every render: region's element can be a new one.
  useLayoutEffect(() => {
    latest.current = home;
    if (region.current) homes.set(region.current, { home: () => latest.current(), preventScroll });
  });
}

/**
 * homeOf returns region's home, or null while it has none that can hold
 * focus.
 */
export function homeOf(region: Element): HTMLElement | null {
  const home = homes.get(region)?.home();
  return canHoldFocus(home) ? home : null;
}

/**
 * arriveAt gives focus to title, of what opened, e.g. an error or a
 * conversation, or to the field where typing is the next step, e.g. a code's, or
 * to the button that says what runs, of a dialog whose change started by itself.
 * A title has no ring before any press, where the browser would draw one. A
 * browser that would draw it all the same keeps its own start then, the top of
 * the document.
 *
 * A title can come late. It leaves alone a member who went on beside the page,
 * e.g. to a message being written, or in a text field. One that comes while the
 * whole page is hidden waits until it shows; the member's next press ends the
 * wait. What hides the page has a title that shows meanwhile: that one takes
 * focus at once, also from a text field, which gets it back after (useCovered).
 */
export function arriveAt(title: HTMLElement | null, options?: Scrolling): void {
  if (untouched() && !readsFocusVisible()) return;
  if (!title) return;
  if (isPageHidden() && title.checkVisibility({ visibilityProperty: true })) {
    giveFocus(title, { ...options, opening: true });
    return;
  }

  if (isBesidePage() || isInTextField()) return;
  if (isPageHidden()) {
    opened = { title, options };
    return;
  }
  giveFocus(title, { ...options, opening: true });
}

/**
 * readsFocusVisible reports whether the browser knows focus()'s
 * focusVisible: Chrome does from 145, Safari from 18.4
 * (https://developer.mozilla.org/en-US/docs/Web/API/HTMLElement/focus#browser_compatibility).
 */
function readsFocusVisible(): boolean {
  let reads = false;
  document.createElement("i").focus({
    get focusVisible() {
      reads = true;
      return false;
    },
  });
  return reads;
}

/**
 * arriveIn gives focus to the home of region, a page's box, as a page opens in
 * it or F6 goes to it: at once, or as soon as it can take it, since a page
 * opened from the sidebar's drawer or a menu is inert until that has closed,
 * and one that comes while the whole page is hidden waits until it shows. The
 * member's next press ends the wait. Before any press region itself takes it,
 * without a ring: React Aria's list would draw one. A browser that would draw
 * one round region too keeps its own start, as in arriveAt.
 */
export function arriveIn(region: HTMLElement): void {
  if (untouched() && !readsFocusVisible()) return;
  arriving = region;
  arrive();
}

/**
 * arrive gives focus to what waits for it, once that can take it: the title
 * arriveAt was asked for, or the home arriveIn was, and then the next home while
 * one stands in. Each change of the page asks again.
 */
function arrive(): void {
  if (!opened && !arriving && !standingIn) return;
  // Not asked of every change of the page: it has the browser work out styles on
  // the spot, which would keep an overlay's closing animation from ending as the
  // theme switches (applyTheme).
  if (isPageHidden()) return;

  if (opened) {
    const { title, options } = opened;
    opened = undefined;
    // It takes the turn of the page it is in, as when nothing hides that. If it
    // has gone since, settle finds the open page's home.
    arriving = undefined;
    arriveAt(title, options);
    return;
  }

  if (arriving) {
    const region = arriving;
    const home = homeOf(region);
    if (!home) return;
    arriving = undefined;

    // 1. Focus the region, also on the way to its home.
    // NOTE: React Aria's list takes focus on its last row when it comes from
    // an element after the list, as a drawer or a menu is drawn (react-aria,
    // useSelectableCollection), which its docs do not say.
    focusBox(region);
    if (untouched()) return;
    // 2. Focus its home, from before it.
    giveFocus(home);
    standInFor(region, home);
    return;
  }

  if (!standingIn) return;
  const { region, home: was } = standingIn;
  if (document.activeElement !== was) {
    standingIn = undefined;
    return;
  }
  const home = homeOf(region);
  if (!home) return;
  // This does nothing while home still has focus.
  giveFocus(home, { preventScroll: homes.get(region)?.preventScroll });
  standInFor(region, home);
}

/**
 * focusBox focuses box, the page's, which can take focus only while it has
 * it. One that always could would take it at every press on plain text in the
 * page: the next key would draw a ring round the whole page, and Tab would
 * start from its top.
 */
function focusBox(box: HTMLElement): void {
  box.tabIndex = -1;
  giveFocus(box, { opening: true });
  // Adding the same listener again does nothing.
  box.addEventListener("focusout", leaveBox);
}

/**
 * leaveBox takes from the page's box that it can take focus, once it lost it.
 */
function leaveBox({ currentTarget: box }: FocusEvent): void {
  // The browser's window lost focus, not the box: the member comes back to it.
  if (!(box instanceof HTMLElement) || document.activeElement === box) return;
  box.removeAttribute("tabindex");
}

/**
 * standInFor notes that home, region's, took focus: for good, or, while
 * something in region is loading, until the next home comes. So mail that
 * comes to an empty place later takes no focus.
 */
function standInFor(region: Element, home: HTMLElement): void {
  standingIn = region.querySelector("[aria-busy=true]") ? { region, home } : undefined;
}

/**
 * holdFocus notes that control took focus. The page hears no focusin as focus
 * goes into a frame: only the window of the frame's own document gets an event,
 * focus (https://html.spec.whatwg.org/multipage/interaction.html#focus-update-steps).
 * So whoever shows a frame a member can enter listens for it there, and calls
 * holdFocus with the frame.
 */
export function holdFocus(control: HTMLElement): void {
  // What waited to be enabled has focus now, or the member went elsewhere.
  waiting = null;
  letGo = false;
  sight?.disconnect();
  // The page's box has focus where a page starts before any press, or on the
  // way to its home: it is no control to come back to. What was held before it
  // goes too, or settle would give focus to a home as the member leaves the box.
  if (control.matches(pageSelector)) {
    held = [];
    return;
  }

  const within = around(control);
  const layer = layerOf(within);
  const shown = shownBy(control);
  held = [{ control, shown, within, layer }, ...heldBefore(layer)];
  outOfSight.delete(shown);
  wentAt.delete(shown);
  for (const one of held) sight?.observe(one.shown);
}

/**
 * noteFocus holds control, which has focus or just lost it, unless it is known
 * to have had it. The page does not hear of every control that takes focus:
 * code can stop the event, as React Aria does for a menu's button tapped while
 * nothing had focus, and there is none while the window is in the background.
 */
function noteFocus(control: HTMLElement): void {
  // One the member had let go of has focus again, or had it, unheard.
  if (letGo || control !== held[0]?.control) holdFocus(control);
}

/**
 * shownBy returns what the member sees control by: the label around it, else
 * control itself. React Aria clips the input of a checkbox or a radio button
 * to nothing, so it is never in sight, and draws its box in the label around it
 * (https://react-aria.adobe.com/VisuallyHidden).
 */
function shownBy(control: HTMLElement): Element {
  return control.closest("label") ?? control;
}

/**
 * around returns element and every element it sits in, itself first.
 */
function around(element: Element): readonly Element[] {
  const within: Element[] = [];
  for (let at: Element | null = element; at; at = at.parentElement) within.push(at);
  return within;
}

/**
 * layerOf returns the one of within, an element and those it sits in, that is
 * its layer. React Aria draws each overlay right under the body unless it is
 * told otherwise (https://react-aria.adobe.com/PortalProvider), beside the
 * page.
 */
function layerOf(within: readonly Element[]): Element | undefined {
  return within.find(
    (element) => element.parentElement === document.body || element.hasAttribute("data-layer"),
  );
}

/**
 * covers reports whether layer kept the member from the rest of the page while
 * it was there; one that has gone tells as it last was. What React Aria draws
 * does, unless it is told otherwise (https://react-aria.adobe.com/Popover,
 * isNonModal). What has data-layer does only while it is aria-modal, e.g. the
 * compose window on a phone. What hides the page for a moment (useCovered)
 * counts as not covering it: it gives focus back itself.
 */
function covers(layer: Element | undefined): boolean {
  return layer?.matches(":not([data-layer]), [aria-modal='true']") ?? false;
}

/**
 * heldBefore returns what stays held once focus is in layer: not layer's own
 * control, nor those of the layers entered from it. So held has at most one
 * control of a layer, and never leads to a dialog or a toast the member left.
 */
function heldBefore(layer: Element | undefined): readonly Held[] {
  return held.slice(held.findIndex((one) => one.layer === layer) + 1);
}

/**
 * isOnlyDisabled reports whether control is still shown, so it may be enabled
 * again.
 */
function isOnlyDisabled(control: HTMLElement | null): boolean {
  return control !== null && control.matches(":disabled") && control.checkVisibility();
}

/**
 * placeForFocus returns what takes focus: the latest control held, unless it
 * has gone, else the innermost home around it that can hold focus, with its
 * region, else the same for the control held before it, and so on, and last the
 * open page's home; null while there is none. It may be a control that is still
 * disabled. preventScroll says whether the page stays where it is.
 */
function placeForFocus(): {
  element: HTMLElement;
  region?: Element;
  preventScroll: boolean;
} | null {
  for (const { control, shown, within } of held) {
    if (canHoldFocus(control) || isOnlyDisabled(control))
      return { element: control, preventScroll: true };
    for (const element of within) {
      const home = homeOf(element);
      if (home)
        return {
          element: home,
          region: element,
          preventScroll: homes.get(element)?.preventScroll || hasReadOn(shown),
        };
    }
  }
  // Nothing in the page had focus, e.g. as its address opened the compose
  // window. The member closed that and went nowhere, so the page does not scroll.
  const page = document.querySelector(pageSelector);
  const home = page && homeOf(page);
  return home ? { element: home, region: page, preventScroll: true } : null;
}

/**
 * noteLetGo notes that the member let go of the latest held control. A layer
 * that closed before that is not one they come back from, so it is dropped.
 */
function noteLetGo(): void {
  held = held.filter(({ layer }) => layer?.isConnected);
  letGo = true;
}

/**
 * settle gives focus a place once the control that had it has gone and nothing
 * else took it, and notes when the member let go of it instead. While there is
 * no place, e.g. as a closing menu still keeps the page inert, or it is hidden
 * or disabled, each change of the page asks again.
 */
function settle(): void {
  const focused = document.activeElement;
  if (canHoldFocus(focused)) {
    noteFocus(focused);
    waiting = null;
    return;
  }

  // No control has gone: nothing has had focus yet, or the member left the
  // page's box, e.g. by a press on plain text.
  if (held.length === 0) return;

  if (letGo) {
    const closed = held.findIndex(({ layer }) => !layer?.isConnected && covers(layer));
    // Nothing that covered the page has gone: at most the control itself, or what
    // lay beside the page, e.g. a toast. So nothing moves.
    if (closed === -1) return;
    // What covered the page has gone, e.g. a menu that a press outside it closed.
    // The member can be nowhere else in the page, so focus goes back to where it
    // was before, as at any other close.
    held = held.slice(closed);
  }

  const place = placeForFocus();
  if (!place) return;
  const { element, region, preventScroll } = place;
  // The browser took focus from the control, so the member did not let go of
  // it, and its home takes focus if it goes meanwhile.
  if (isPageHidden()) return;
  if (isOnlyDisabled(element)) {
    waiting = element;
    return;
  }

  // The control is still there and was not disabled: the member let go of it,
  // e.g. by a press on an empty part of the page or by a phone keyboard's Done.
  // One that was inert or hidden for a moment, while no home could take focus
  // either, looks the same once it is back: it gets none back, and its home takes
  // none once it goes. So what covers a page of the app takes focus itself, e.g.
  // a dialog, or gives it back as it goes (useCovered).
  if (element === held[0]?.control && element !== waiting) {
    noteLetGo();
    return;
  }
  // A page without a home yet, e.g. while it loads.
  if (element.matches(pageSelector)) {
    arriveIn(element);
    return;
  }
  giveFocus(element, { preventScroll });
  if (region) standInFor(region, element);
}

/**
 * notePress notes the member's press, which ends the wait for a page or a title
 * that cannot take focus yet.
 */
function notePress(by: "key" | "pointer"): void {
  pressed = by;
  arriving = undefined;
  opened = undefined;
}

// The build renders the page's shell without a browser.
if (typeof document !== "undefined") {
  document.addEventListener(
    "focusin",
    (event) => {
      if (event.target instanceof HTMLElement) holdFocus(event.target);
    },
    true,
  );
  // What loses focus had it, whether or not the page heard it take it, and the
  // event names it (https://www.w3.org/TR/uievents/#event-type-focusout).
  document.addEventListener(
    "focusout",
    ({ target }) => {
      if (!(target instanceof HTMLElement)) return;
      noteFocus(target);
      // Not at once: while code takes a control away, it is still in the page
      // here. A microtask runs as soon as no code runs any more
      // (https://html.spec.whatwg.org/multipage/webappapis.html#clean-up-after-running-script),
      // so by then it has gone, or what the code gave focus to has it. When the
      // member presses or tabs elsewhere, no code runs: settle then comes
      // before the next control has focus, and even before this one can go for
      // having lost it, e.g. a field that closes. So their own move stands.
      queueMicrotask(settle);
    },
    true,
  );
  // Two controls send no focusout as the member lets go of them, so the press
  // tells: one that was disabled has lost focus before, and a frame sends none.
  // A right or middle press sends auxclick in place of click, at the button's
  // release. A right one sends contextmenu too, on some platforms at the press
  // (https://www.w3.org/TR/pointerevents4/#click-auxclick-and-contextmenu), so it
  // counts even if the browser's menu then keeps the release from the page.
  for (const press of ["click", "auxclick", "contextmenu"]) {
    document.addEventListener(
      press,
      () => {
        if (!canHoldFocus(document.activeElement)) noteLetGo();
      },
      true,
    );
  }
  document.addEventListener(
    "keydown",
    ({ ctrlKey, metaKey, altKey, key }) => {
      // These are no move in the page: a shortcut, or how a member comes back to
      // the browser's tab. Close to React Aria's own record, which counts Option
      // on a Mac (react-aria, useFocusVisible).
      if (!ctrlKey && !metaKey && !altKey && key !== "Shift") notePress("key");
    },
    true,
  );
  // Safari gives a clicked link no focus: what it sits in keeps it, or nothing
  // has it. The link then has it before the router acts on the click, as in other
  // browsers, so whether the member went on since can be told (isBesidePage,
  // useArrival).
  document.addEventListener(
    "click",
    ({ target }) => {
      if (!(target instanceof Element)) return;
      const link = target.closest<HTMLElement>("a[href]");
      link?.focus({ preventScroll: true, focusVisible: false });
    },
    true,
  );
  document.addEventListener(
    "pointerdown",
    () => {
      notePress("pointer");
      // NOTE: at a press on plain text in it Chromium leaves focus on the page's
      // box, so the next Tab would start from its top, not from the press.
      // Firefox and WebKit start from the press.
      const active = document.activeElement;
      if (active instanceof HTMLElement && active.matches(pageSelector)) active.blur();
    },
    true,
  );
  // Every way a control can go, whoever drew it: removed, hidden, inert. One
  // that only a media or container query hides changes nothing in the page: the
  // browser then takes focus from it, and its focusout asks settle
  // (https://html.spec.whatwg.org/multipage/webappapis.html#update-the-rendering).
  new MutationObserver(() => {
    arrive();
    settle();
  }).observe(document, {
    subtree: true,
    childList: true,
    attributes: true,
  });
}
