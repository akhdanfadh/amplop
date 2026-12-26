import { useEffect, type RefObject } from "react";
import { useRouter } from "@tanstack/react-router";
import {
  arriveIn,
  canHoldFocus,
  focusHolder,
  nothingHasFocus,
  pageSelector,
} from "@/lib/focus-home";

const ownSelector = `${pageSelector}, [data-slot=top-bar-slot]`;
const frameSelector = "[data-slot=sidebar-wrapper]";

/**
 * The link outside the page and its bar that the member last clicked, with the
 * address it had then, until a move begins. A leave warning can come between.
 */
let clicked: { link: HTMLAnchorElement; address: string } | undefined;

/**
 * The link the member picked the open page by, or the one that loads: undefined
 * where they clicked none outside the page, e.g. on Back or where the app moved
 * by itself. It outlives the frame: Settings opens in another than mail.
 */
let pick: HTMLAnchorElement | undefined;

/**
 * useArrival starts the keyboard in page, the box a frame's pages open in,
 * as the frame opens, the first load included, and each time another page
 * opens in it: on the page's home (useFocusHome), when nothing has focus or
 * only the page's box does, or when the member picked the page by a link outside
 * it: in the frame around it, e.g. the sidebar, the member menu, or a banner, or
 * beside it, e.g. in the compose window.
 *
 * Focus on any other control stays: where the member picked nothing, e.g. on
 * Back or as the words they typed open their results, and where they went on to
 * it while the page loaded. What opens in the reading pane, e.g. a conversation,
 * takes focus by itself all the same, as arriveAt says.
 */
export function useArrival(page: RefObject<HTMLElement | null>): void {
  const router = useRouter();
  useEffect(() => {
    let moving = false;
    const arrive = () => {
      if (page.current && (nothingHasFocus() || isAtPick())) arriveIn(page.current);
    };
    arrive();
    const unsubscribes = [
      router.history.subscribe(({ action, location }) => {
        // A redirect goes on with the move it answers. Each in this app says
        // replace itself, so it is a REPLACE.
        if (moving && action.type === "REPLACE") return;
        moving = true;
        // A link opened in a new tab stays noted, and Back may go to its address.
        pick =
          action.type === "PUSH" && clicked && leadsTo(clicked.address, location.href)
            ? clicked.link
            : undefined;
        clicked = undefined;
      }),
      router.subscribe("onResolved", () => {
        moving = false;
      }),
      // The router says the same as it runs the open page's checks again,
      // which opens nothing (hrefChanged).
      router.subscribe("onRendered", ({ hrefChanged }) => {
        if (hrefChanged) arrive();
      }),
    ];
    return () => unsubscribes.forEach((unsubscribe) => unsubscribe());
  }, [router, page]);
}

/**
 * leadsTo reports whether address, a whole one, is href, a path on this site
 * with its search and hash.
 */
function leadsTo(address: string, href: string): boolean {
  return new URL(href, address).href === address;
}

/**
 * noteClick notes the link the member clicked, by keyboard too, unless it is
 * one of the page or its bar.
 */
function noteClick({ target }: MouseEvent): void {
  if (!(target instanceof Element)) return;
  const link = target.closest<HTMLAnchorElement>("a[href]");
  if (!link) return;
  clicked = link.closest(ownSelector) ? undefined : { link, address: link.href };
}

// The build renders the page's shell without a browser.
if (typeof document !== "undefined") document.addEventListener("click", noteClick, true);

/**
 * isAtPick reports whether focus is still where the member picked the page: on
 * the link, or, once that has gone with its drawer or menu, in the frame, where
 * what opened that gets focus back. A member who went on from there to another
 * control of the frame cannot be told apart, and is still taken to the page.
 */
function isAtPick(): boolean {
  const active = focusHolder();
  if (!pick || !active) return false;
  if (active === pick) return true;
  if (canHoldFocus(pick)) return false;
  return active.closest(frameSelector) !== null && !active.closest(ownSelector);
}
