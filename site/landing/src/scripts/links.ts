// In-page links are plain anchors: global.css glides them to their
// section (scroll-behavior, jumping with reduced motion) and stops it
// under the sticky header (scroll-padding-top). The wordmark's #top goes
// back to the page's top and leaves its address plain, as the page's own.
addEventListener("hashchange", () => {
  if (location.hash === "#top") history.replaceState(null, "", location.pathname + location.search);
});

// The nav marks the section in view: the last one whose top has passed
// a line a little above the middle of the window, or, scrolled to the
// bottom, the last section, which a tall window may never bring up to
// the line. Above the first section, in the hero, none is marked. A
// section a link has jumped to stays marked until the visitor scrolls
// on, as the line can't tell it: after the jump a short section's next
// one may have passed the line too, and at the bottom of a tall window
// the last few sections' links all end in the same place.
const sectionLinks = new Map(
  [...document.querySelectorAll<HTMLAnchorElement>('#links a[href^="#"]')].map((link) => [link.hash.slice(1), link]),
);
const sections = [...sectionLinks.keys()].flatMap((id) => document.getElementById(id) ?? []);
let jumpedTo: HTMLElement | undefined;
const mark = () => {
  const line = innerHeight * 0.45;
  const root = document.documentElement;
  const atBottom = root.scrollTop + innerHeight >= root.scrollHeight - 2;
  const current =
    jumpedTo ?? (atBottom ? sections.at(-1) : sections.findLast((section) => section.getBoundingClientRect().top <= line));
  for (const [id, link] of sectionLinks) {
    if (id === current?.id) link.setAttribute("aria-current", "true");
    else link.removeAttribute("aria-current");
  }
};
// At most once a frame, however often the window scrolls.
let pending = false;
const markSoon = () => {
  if (pending) return;
  pending = true;
  requestAnimationFrame(() => {
    pending = false;
    mark();
  });
};

// The jump's own scroll events, smooth or instant, come at most a frame
// apart, so a scroll that comes 200 ms after the last one is the
// visitor's.
let jumping: ReturnType<typeof setTimeout> | undefined;
const jumpGoesOn = () => {
  clearTimeout(jumping);
  jumping = setTimeout(() => (jumping = undefined), 200);
};
addEventListener("click", (event) => {
  const link = event.target instanceof Element ? event.target.closest<HTMLAnchorElement>('a[href^="#"]') : null;
  const section = sections.find((section) => section.id === link?.hash.slice(1));
  if (!section) return;
  jumpedTo = section;
  jumpGoesOn();
  mark();
});
addEventListener(
  "scroll",
  () => {
    if (jumping) jumpGoesOn();
    else jumpedTo = undefined;
    markSoon();
  },
  { passive: true },
);
addEventListener("resize", markSoon);
mark();
