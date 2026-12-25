import { useLayoutEffect, useRef, type RefObject } from "react";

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
 * Each region's home. A region that has gone keeps its own while a control
 * that sat in it is held, so what replaced the region can still take focus.
 */
const homes = new WeakMap<Element, Home>();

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
 * useFocusHome gives focus to what home returns, region itself by default,
 * when the control holding focus inside region goes: it is removed, hidden,
 * or made inert. What home returns must take focus: a heading or a box, region
 * included, needs tabIndex -1. Call the hook in the component that draws
 * region, so it runs as region appears.
 *
 * Of regions inside each other, the innermost whose home can hold focus takes
 * it. Where none can, focus goes back to where it was before it entered the
 * control's layer, e.g. to what opened a dialog; if that has gone too, to the
 * regions around it, and so on. The page is a layer, and so is what React Aria
 * draws over it, e.g. a menu or a dialog. Any other part that focus goes to and
 * comes back from is one too: what lies beside the page while it stays in use,
 * e.g. the toasts, or hides it for a moment (useCovered). It needs the attribute
 * data-layer.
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
 * list.
 */
export function useFocusHome(
  region: RefObject<HTMLElement | null>,
  home: Home = () => region.current,
): void {
  const latest = useRef(home);
  // On every render: region's element can be a new one.
  useLayoutEffect(() => {
    latest.current = home;
    if (region.current) homes.set(region.current, () => latest.current());
  });
}

/**
 * holdFocus notes that control took focus. The page hears no focusin as focus
 * goes into a frame: only the window of the frame's own document gets an event,
 * focus (https://html.spec.whatwg.org/multipage/interaction.html#focus-update-steps).
 * So whoever shows a frame a member can enter listens for it there, and calls
 * holdFocus with the frame.
 */
export function holdFocus(control: HTMLElement): void {
  const within = around(control);
  const layer = layerOf(within);
  const shown = shownBy(control);
  held = [{ control, shown, within, layer }, ...heldBefore(layer)];
  // What waited to be enabled has focus now, or the member went elsewhere.
  waiting = null;
  letGo = false;
  outOfSight.delete(shown);
  wentAt.delete(shown);
  sight?.disconnect();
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
 * has gone, else the innermost home around it that can hold focus, else the
 * same for the control held before it, and so on; null while there is none. It
 * may be a control that is still disabled. preventScroll says whether the page
 * stays where it is.
 */
function placeForFocus(): { element: HTMLElement; preventScroll: boolean } | null {
  for (const { control, shown, within } of held) {
    if (canHoldFocus(control) || isOnlyDisabled(control))
      return { element: control, preventScroll: true };
    for (const element of within) {
      const home = homes.get(element)?.();
      if (canHoldFocus(home)) return { element: home, preventScroll: hasReadOn(shown) };
    }
  }
  return null;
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
  const { element, preventScroll } = place;
  // Hidden by visibility, e.g. with the whole page (useCovered): nothing can take
  // focus. The browser took it from the control, so the member did not let go
  // of it, and its home takes focus if it goes meanwhile.
  if (!element.checkVisibility({ visibilityProperty: true })) return;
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
  element.focus({ preventScroll });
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
  // Every way a control can go, whoever drew it: removed, hidden, inert. One
  // that only a media or container query hides changes nothing in the page: the
  // browser then takes focus from it, and its focusout asks settle
  // (https://html.spec.whatwg.org/multipage/webappapis.html#update-the-rendering).
  new MutationObserver(settle).observe(document, {
    subtree: true,
    childList: true,
    attributes: true,
  });
}
