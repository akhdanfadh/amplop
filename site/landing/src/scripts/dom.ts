// What the page's scripts share: element lookup, the visitor's motion
// and colour preferences, and the helpers that move what changes: swap,
// stagger, resettle, fold, and reheight.

// byId returns the element with id, of the type the caller names. The
// page's markup has every id these scripts ask for, so a missing one is a
// bug in the page, and throws.
export function byId<T extends HTMLElement = HTMLElement>(id: string): T {
  const element = document.getElementById(id);
  if (!element) throw new Error(`No element #${id}`);
  return element as T;
}

export const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
export const systemDark = matchMedia("(prefers-color-scheme: dark)");

// swap shows the i-th child of el, a .swap, and hides the others, which
// keep their room (global.css "Swap").
export function swap(el: HTMLElement, i: number): void {
  [...el.children].forEach((child, j) => child.classList.toggle("on", j === i));
}

// stagger returns the delay in ms of the i-th of a group moving together:
// each gap 10 ms shorter than the one before, from first down to least.
//
// DESIGN: shrinking gaps make the group gather pace instead of ticking
// like a clock.
export function stagger(i: number, first: number, least = 20): number {
  let delay = 0;
  for (let j = 0; j < i; j++) delay += Math.max(least, first - 10 * j);
  return delay;
}

// moveBy puts el shift px below its place at once, then lets it slide
// back to its place.
function moveBy(el: HTMLElement, shift: number): void {
  if (!shift) return;
  el.style.transition = "none";
  el.style.transform = `translateY(${shift}px)`;
  // Reading layout applies the shift before the transition comes back.
  void el.offsetHeight;
  el.style.transition = "";
  el.style.transform = "";
}

// panelOf returns the example's panel that holds el, and its blocks, the
// panel's children, which it centres as one group.
function panelOf(el: HTMLElement): HTMLElement[] {
  const panel = el.closest<HTMLElement>(".viz");
  return panel ? ([...panel.children] as HTMLElement[]) : [];
}

// resettle runs change, which resizes a block of el's panel, then slides
// each block from where it stood to the place the panel's centring gives
// it, instead of letting it jump. With reduced motion they jump.
export function resettle(el: HTMLElement, change: () => void): void {
  const blocks = panelOf(el);
  const before = blocks.map((block) => block.getBoundingClientRect().top);
  change();
  if (reduceMotion.matches) return;
  blocks.forEach((block, i) => moveBy(block, (before[i] ?? 0) - block.getBoundingClientRect().top));
}

// The page's easing (global.css --ease), for motion run from script.
const ease = () => getComputedStyle(document.documentElement).getPropertyValue("--ease").trim() || "ease-out";

// putBack returns a leaving row to the list's flow and its own border.
function putBack(row: HTMLElement): void {
  row.inert = false;
  row.classList.remove("leaving");
  row.style.top = "";
  row.style.borderTopWidth = "";
}
const folds = new WeakMap<HTMLElement, number>();
const running = new WeakMap<HTMLElement, Animation[]>();
// The app's list change and fade, in ms (web/DESIGN.md "Motion").
const slide = 200;
const fade = 150;

// fold shows or hides rows of a list, after show: a Map from row to
// whether it shows. A row leaving stops taking room at once and fades
// where it stood, while the rows after it slide into its place; a row
// coming back takes its place, the rows after it slide aside, and it
// fades in as they finish. The list's own height moves from old to new
// with the rows, so its panel centres it again on every frame and what
// hangs from it moves along. A newer fold of the same list takes over
// from wherever everything stands. With reduced motion nothing slides
// or resizes; rows still fade. The promise settles true once every row
// is in place and fully shown or gone, or false once a newer fold takes
// over.
//
// DESIGN: a row that went is hidden, not only faded, so screen readers
// skip it as well, and a leaving row is inert from its first frame, so
// nothing in it takes a click or focus while it fades.
//
// DESIGN: the list's height is a layout property, which the app's motion
// leaves alone (web/DESIGN.md "Motion"). This is a deliberate exception:
// one list of a few rows, so a layout per frame costs next to nothing,
// and it keeps the panel's centring and the Undo bar docked under the
// list moving with the rows instead of jumping when the list changes
// size.
export async function fold(list: HTMLElement, show: Map<HTMLElement, boolean>): Promise<boolean> {
  const turn = (folds.get(list) ?? 0) + 1;
  folds.set(list, turn);
  const rows = [...list.children] as HTMLElement[];

  // 1. Note where the list and each row stand and how opaque each row is,
  // mid-motion included, then stop a fold still running: this one starts
  // from there.
  const box = list.getBoundingClientRect();
  const offset = (row: HTMLElement, top: number) => row.getBoundingClientRect().top - top;
  const before = new Map(rows.map((row) => [row, offset(row, box.top)]));
  const opacity = new Map(rows.map((row) => [row, row.hidden ? 0 : +getComputedStyle(row).opacity]));
  for (const animation of running.get(list) ?? []) animation.cancel();

  // 2. Hide and show. A leaving row comes out of the flow where it
  // stands, keeping its border, so the list takes its new height at once.
  const leaving: HTMLElement[] = [];
  const arriving: HTMLElement[] = [];
  for (const [row, shown] of show) {
    const gone = row.hidden || row.classList.contains("leaving");
    if (shown && (gone || (opacity.get(row) ?? 1) < 1)) {
      row.hidden = false;
      putBack(row);
      row.classList.remove("faded");
      arriving.push(row);
    } else if (!shown && !row.hidden) {
      if (!row.classList.contains("leaving")) {
        row.style.top = `${(before.get(row) ?? 0) - list.clientTop}px`;
        row.style.borderTopWidth = getComputedStyle(row).borderTopWidth;
        row.inert = true;
        row.classList.add("leaving", "faded");
      }
      leaving.push(row);
    }
  }

  // 3. Slide each row that moved, and the list's height, from where they
  // stood to their new places. A row's place is its offset in the list,
  // as the list carries its rows while the panel centres it.
  const animations: Animation[] = [];
  const easing = ease();
  let moved = false;
  if (!reduceMotion.matches) {
    // Measure every new place before animating anything: the list's
    // animation gives it its old height again.
    const now = list.getBoundingClientRect();
    const shifts = rows
      .filter((row) => !row.hidden && !leaving.includes(row) && (opacity.get(row) ?? 0) > 0)
      .map((row) => [row, (before.get(row) ?? 0) - offset(row, now.top)] as const)
      .filter(([, shift]) => Math.abs(shift) >= 0.5);
    if (Math.abs(now.height - box.height) >= 0.5) {
      animations.push(list.animate([{ height: `${box.height}px` }, { height: `${now.height}px` }], { duration: slide, easing }));
    }
    for (const [row, shift] of shifts) {
      moved = true;
      animations.push(row.animate([{ transform: `translateY(${shift}px)` }, { transform: "none" }], { duration: slide, easing }));
    }
  }
  for (const row of leaving) {
    animations.push(row.animate([{ opacity: opacity.get(row) ?? 1 }, { opacity: 0 }], { duration: fade, easing }));
  }
  // A row coming back starts to show only once the rows sliding aside
  // have all but cleared its place, so none passes over it.
  for (const row of arriving) {
    const delay = moved ? slide / 2 : 0;
    animations.push(row.animate([{ opacity: opacity.get(row) ?? 0 }, { opacity: 1 }], { duration: fade, delay, easing, fill: "backwards" }));
  }
  running.set(list, animations);

  // 4. Once all of it has run, the rows that left go.
  try {
    await Promise.all(animations.map((animation) => animation.finished));
  } catch {
    return false;
  }
  if (folds.get(list) !== turn) return false;
  for (const row of leaving) {
    row.hidden = true;
    putBack(row);
  }
  return true;
}

// reheight runs change, which changes el's height, then moves the height
// from old to new as fold moves a list's, so a block that changes size
// beside a folding list keeps pace with it. A newer reheight of el takes
// over from where it stands. With reduced motion it jumps.
export function reheight(el: HTMLElement, change: () => void): void {
  // 1. Note the height where it stands, mid-motion if one runs, then stop
  // the motion: the new one starts from there.
  const from = el.getBoundingClientRect().height;
  for (const animation of el.getAnimations()) animation.cancel();

  // 2. Change it, and read the height it ends at.
  change();
  if (reduceMotion.matches) return;
  const to = el.getBoundingClientRect().height;
  if (Math.abs(to - from) >= 0.5) el.animate([{ height: `${from}px` }, { height: `${to}px` }], { duration: slide, easing: ease() });
}
