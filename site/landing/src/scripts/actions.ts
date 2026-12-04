import { byId, fold, reheight } from "./dom.ts";
import { holdPanel, naturalHeight } from "./panel.ts";

// Everyday actions: star toggles; archive and delete take the row out
// of the list and dock the Undo bar under it, as the app's UndoBar
// does: what happened, the conversation's subject, Undo, and Close. The
// words are the app's: the buttons' names and the bar's title are the
// label and done of mail's actionWords, Undo and Close are undoName and
// closeName. The bar stays 10 s, a line along its
// top draining as they pass, paused while the pointer or focus is on it
// or the tab is hidden. Closed by Close or its time, it fades, and then
// the row comes back, so the example can be tried again; Undo takes the
// bar away at once and brings the row back.
//
// DESIGN: the line's animation is the bar's only clock, as in the app,
// so what it shows and when the bar closes cannot drift apart. Script
// runs it, not CSS, so it keeps draining with reduced motion, which
// stops the page's CSS animations (global.css): it is the countdown, not
// decoration (web/DESIGN.md "Motion").
const list = byId("action-list");
const row = byId("action-row");
const dock = byId("undo-dock");
const bar = byId("undo-bar");
const title = byId("undo-title");
const line = byId("undo-line");
let clock: Animation | undefined;

// The panel keeps the height of its tallest state: the whole list, or
// the list a row shorter with the Undo bar docked under it. It measures
// again each time the row is back, the example's first state.
const box = list.parentElement ?? list;
const panel = list.closest<HTMLElement>(".viz");
const measure = panel
  ? holdPanel(
      panel,
      () => {
        const whole = box.offsetHeight;
        return naturalHeight(panel) - whole + Math.max(whole, whole - row.offsetHeight + bar.offsetHeight);
      },
      () => !row.hidden && bar.classList.contains("idle"),
    )
  : () => {};

// bringBack shows the row again as the bar's dock closes, the two in one
// motion, and measures the panel once the row is in place.
const bringBack = async () => {
  reheight(dock, () => dock.classList.remove("open"));
  if (await fold(list, new Map([[row, true]]))) measure();
};
// focusRow gives focus that a closing bar left on the list to the row's
// first button once the row shows, as the app gives it back to the row,
// unless it has moved on meanwhile. Only Undo and Close call it: the
// visitor is at the example then, and focus never scrolls the page.
const focusRow = () => {
  if (document.activeElement === list && !row.hidden && !row.inert) row.querySelector<HTMLElement>("[data-action]")?.focus();
};

// sync pauses the bar's clock while the pointer or focus is on the bar
// or the tab is hidden, and runs it otherwise.
const sync = () => {
  if (!clock || clock.playState === "finished" || bar.classList.contains("idle")) return;
  if (bar.matches(":hover") || bar.contains(document.activeElement) || document.hidden) clock.pause();
  else clock.play();
};

// hide closes the Undo bar, keeping its words and its line where it
// stopped, so it never shows empty while it fades; global.css takes it
// out of reach.
const hide = () => {
  clock?.pause();
  // 1. Move focus off the bar to the list before the bar goes out of
  // reach: focus inside an inert element drops to the page's body.
  if (bar.contains(document.activeElement)) list.focus();

  // 2. Close it.
  bar.classList.add("idle");
  bar.inert = true;
};
// close ends the Undo bar: it fades where it stands, and only then the
// row comes back, so the bar never moves while it fades. It returns once
// the row is back.
async function close() {
  hide();
  await Promise.allSettled(bar.getAnimations().map((animation) => animation.finished));
  await bringBack();
}

row.addEventListener("click", (event) => {
  const button = event.target instanceof Element ? event.target.closest<HTMLButtonElement>("[data-action]") : null;
  if (!button) return;
  const action = button.dataset["action"];
  // The star is named Star whether pressed or not, as the app's row star
  // (StarButton, named by mail's actionWords.star.label): only its pressed
  // state changes.
  if (action === "star") {
    const starred = button.getAttribute("aria-pressed") !== "true";
    button.setAttribute("aria-pressed", String(starred));
    return;
  }
  // 1. Focus the list: the pressed button leaves with its row, which
  // fold makes inert, and focus inside it would drop to the page's body.
  list.focus();

  // 2. The row leaves and the bar's dock opens, in one motion.
  void fold(list, new Map([[row, false]]));
  reheight(dock, () => dock.classList.add("open"));
  title.textContent = action === "archive" ? "Archived" : "Moved to Trash";
  bar.classList.remove("idle");
  bar.inert = false;
  // A new Undo is a new countdown, from full.
  clock?.cancel();
  const mine = line.animate([{ transform: "scaleX(1)" }, { transform: "scaleX(0)" }], { duration: 10_000, fill: "forwards" });
  clock = mine;
  mine.finished.then(
    () => {
      if (clock === mine) void close();
    },
    () => {},
  );
  sync();
});

// Undo takes the bar away at once, as the row coming back is the answer.
// The app fades it here too; in this small box the dock closes as the
// row returns, and a fading bar would be squeezed by it.
byId("undo").addEventListener("click", () => {
  bar.style.transition = "none";
  hide();
  // Reading the style ends the bar's fade before its transition comes back.
  void getComputedStyle(bar).opacity;
  bar.style.transition = "";
  void bringBack().then(focusRow);
});
byId("undo-close").addEventListener("click", () => void close().then(focusRow));
bar.addEventListener("pointerenter", sync);
bar.addEventListener("pointerleave", sync);
bar.addEventListener("focusin", sync);
bar.addEventListener("focusout", () => requestAnimationFrame(sync));
document.addEventListener("visibilitychange", sync);
