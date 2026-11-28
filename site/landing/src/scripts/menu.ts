import { byId } from "./dom.ts";

// The phone menu is a popover that Menu opens (Header.astro), which the
// browser closes on Escape or a click outside it. This closes it on a
// section link, as the page scrolls away under it, and once the header
// is wide enough to show the links in the bar and hides Menu.
const menu = byId("menu");
const links = byId("links");

// A browser without the Popover API (before Chrome 114, Firefox 125,
// Safari 17) loads @oddbird/popover-polyfill; no other browser does.
if (!Object.hasOwn(HTMLElement.prototype, "popover")) void import("@oddbird/popover-polyfill");

// There, hidePopover is missing until the polyfill has loaded. On a
// popover already closed it does nothing.
const close = () => links.hidePopover?.();
links.addEventListener("click", (event) => {
  if (event.target instanceof Element && event.target.closest("a")) close();
});
new ResizeObserver(() => {
  if (!menu.offsetWidth) close();
}).observe(menu);
