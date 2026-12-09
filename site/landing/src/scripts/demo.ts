import { byId } from "./dom.ts";
import { watchFrameTheme } from "./frame-theme.ts";

// The demo's frame: when and where it opens, its failure state, its
// theme, the touch cover, Tab into it, and Reset.
const frame = byId<HTMLIFrameElement>("demo-frame");
const failed = byId("demo-failed");
const cover = byId<HTMLButtonElement>("demo-cover");

// Wide enough for the app's list and reading pane side by side (780 px,
// `Layout` in web/src/hooks/use-layout.ts), the demo opens on a
// conversation: Harbor Coffee's homepage drafts, by the fixed id its seed
// entry carries for this link (site/demo/src/seed.ts). On a phone it opens
// on the inbox. Reset returns to the same place.
const start = frame.clientWidth >= 780 ? "/demo/mail/inbox/c1000000-0000-4000-8000-000000000001" : "/demo/";

// showsDemo tells whether the frame shows the demo: the app, every page
// of which has a heading, or the demo's own word that it can't run in
// this browser (data-demo-stopped, from site/demo/app.patch). A host's
// error page or a browser's has neither, and its contentDocument is
// null when it isn't of this origin.
const showsDemo = () => {
  const doc = frame.contentDocument;
  return Boolean(doc?.querySelector("h1") || doc?.documentElement.hasAttribute("data-demo-stopped"));
};
// The demo's failure state: shown once a load has had time to show the
// app and hasn't, or no load came. While it shows it looks again every
// second, and goes once the app shows up, e.g. after a service worker
// slow to start.
let waiting: ReturnType<typeof setTimeout> | undefined;
const check = () => {
  failed.hidden = showsDemo();
  if (!failed.hidden) waiting = setTimeout(check, 1000);
};
const expect = (ms: number) => {
  clearTimeout(waiting);
  waiting = setTimeout(check, ms);
};

// load opens the demo where it starts: the first time as the visitor
// scrolls toward it, then on Reset. The demo keeps its mail in memory,
// so loading it again starts it over. Loading it with replace() adds no
// history entry of its own; framed, the demo keeps its history in memory
// (site/demo/src/history.ts).
//
// DESIGN: the markup has no src, so a visit that never scrolls toward
// the demo doesn't fetch the app. On a wide screen the frame's top
// already shows at the first screen's foot, under its toolbar, so a
// margin ahead of the screen would load it at once: it loads once its
// top has risen past the screen's bottom fifth, as the visitor starts
// scrolling to it, and draws while the rest of it comes up.
const load = () => {
  near.disconnect();
  failed.hidden = true;
  frame.classList.add("unthemed");
  expect(20_000);
  if (frame.getAttribute("src") === null) frame.src = start;
  else frame.contentWindow?.location.replace(new URL(start, location.href).href);
};
const near = new IntersectionObserver(
  (entries) => {
    if (entries.some((entry) => entry.isIntersecting)) load();
  },
  { rootMargin: "0px 0px -20% 0px" },
);
near.observe(frame);

// The frame stays out of sight, "unthemed" in global.css, from the
// moment load starts it until its load event has put the demo on the
// page's theme, and again while the demo reloads itself
// (site/demo/src/worker.ts): until then the demo paints its own theme,
// which can be the other one. The loading line shows through it
// meanwhile.
frame.addEventListener("load", () => {
  // A frame without a src has loaded an empty page, not the demo.
  if (frame.getAttribute("src") === null) return;
  watchFrameTheme();
  frame.classList.remove("unthemed");
  // Only the demo's own page, of this origin, can be watched. A page
  // kept for the back button (persisted) comes back as it was, with no
  // load event to show it again.
  if (frame.contentDocument) {
    frame.contentWindow?.addEventListener("pagehide", (event) => {
      if (!event.persisted) frame.classList.add("unthemed");
    });
  }
  // The demo starts its fake API before it draws, and may reload once
  // to do so: give it time to show its first page. While the failure
  // state shows, keep looking every second, so a load that recovers
  // takes it away at once.
  expect(failed.hidden ? 10_000 : 1000);
});

// The touch cover: a tap lifts it and sends focus into the frame, which
// the demo takes as the visitor reaching in (site/demo/src/framed.ts);
// it comes back once the frame has left the screen, so a later swipe
// over the frame scrolls the page again. global.css hides it while the
// failure state shows.
cover.addEventListener("click", () => {
  cover.hidden = true;
  frame.focus();
});
new IntersectionObserver((entries) => {
  if (entries.some((entry) => !entry.isIntersecting)) cover.hidden = false;
}).observe(frame);

// Tab from the toolbar into the frame lands on the app's sidebar, which
// the app fixes to the frame's own window, and Chromium then leaves the
// page where it is, the frame below the window's foot. So the page
// brings the frame into view as Tab moves focus into it, gliding or
// jumping as global.css's scroll-behavior says. A click into the frame
// moves nothing: the frame is in view already, under the pointer.
// NOTE: the frame element gets no focus event as focus moves into its
// page; the page's window gets a blur. The frame is the active element
// by the next frame (in Firefox only after the blur), and the glide
// starts after WebKit's own small scroll to the focused control, which
// would stop one started sooner.
let tabbing = false;
addEventListener("keydown", (event) => {
  tabbing = event.key === "Tab";
});
addEventListener("pointerdown", () => {
  tabbing = false;
});
addEventListener("blur", () => {
  requestAnimationFrame(() => {
    if (tabbing && document.activeElement === frame) frame.scrollIntoView({ block: "nearest" });
  });
});

// Reset: the demo starts over. The new demo waits again for the visitor
// to reach in; focus stays on Reset.
byId("demo-reset").addEventListener("click", load);
