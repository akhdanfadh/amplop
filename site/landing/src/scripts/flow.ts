import { reduceMotion } from "./dom.ts";

// How it's built: a dot runs along each arrow once, when that arrow is
// well inside the screen; stacked on a narrow screen, each arrow in its
// turn.
if (!reduceMotion.matches) {
  const seen = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        entry.target.classList.add("go");
        seen.unobserve(entry.target);
      }
    },
    { rootMargin: "0px 0px -25% 0px" },
  );
  for (const arrow of document.querySelectorAll(".arrow")) seen.observe(arrow);
}
