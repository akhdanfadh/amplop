import { byId, reduceMotion, stagger } from "./dom.ts";

// The merge scene: three accounts' inboxes merge into one list of all
// their rows by time, rest, part back into the inboxes, rest, and merge
// again, each move starting where the last one ended. The markup holds
// the rows newest first, so a row's index is its place in the merged
// list. It runs while the hero is on screen, the tab is visible, and the
// visitor hasn't paused it (WCAG 2.2.2). With reduced motion it shows the
// inboxes, then the list, once, by fading out and in: nothing moves.
//
// DESIGN: inboxes and rows move by transform; a row's clip and its time
// follow, and its text box's end margin, contained to the row. A row
// keeps the merged list's size throughout: in an inbox it is clipped to
// the inbox's width and its shorter height there, its text ending at the
// clip with an ellipsis.

type State = "hidden" | "split" | "merged";

const stage = byId("stage");
const steps = document.querySelectorAll<HTMLElement>(".scene-steps [data-step]");
const toggle = byId<HTMLButtonElement>("scene-toggle");
const toggleText = byId("scene-toggle-text");
const inboxes = [...stage.querySelectorAll<HTMLElement>(".acc")];
const list = stage.querySelector<HTMLElement>(".all");
const rows = [...stage.querySelectorAll<HTMLElement>(".row")];

// An inbox's header, its bottom border included, in px. A row's height,
// in the merged list and in an inbox, follows the stage's (layout).
const headerHeight = 36;
// The space between two inboxes, at least, in px.
const inboxGap = 14;

// How long each state holds before the next move, in ms, the move into
// it included. The three inboxes are the problem, which only needs to
// register; the one inbox is the answer, which should dominate: so the
// inboxes arrive as the headline rises, the first split is short, and
// from then on the list holds twice as long as the inboxes.
const holds: Record<State, number> = { hidden: 250, split: 3000, merged: 6000 };
// The first split's hold, so the answer shows within about 3 s of load;
// with reduced motion, how long the inboxes show before the list fades in.
const firstSplit = 1400;
const following: Record<State, State> = { hidden: "split", split: "merged", merged: "split" };

let state: State = "hidden";
// Whether the scene has merged yet, which ends the first split.
let mergedOnce = false;
let timer: ReturnType<typeof setTimeout> | undefined;
let paused = false;
let onScreen = false;

// place moves el to x, y, starting after delay ms.
const place = (el: HTMLElement, x: number, y: number, delay: number, extra = "") => {
  el.style.transform = `translate(${x}px, ${y}px)${extra}`;
  el.style.setProperty("--delay", `${delay}ms`);
};

// layout sizes and places every inbox and row for the current state;
// revealing, the scene's first appearance, rows arrive with their inbox.
const layout = (revealing = false) => {
  if (!list) return;
  const width = stage.clientWidth;
  const height = stage.clientHeight;
  // An inbox is its 1 px border, its header, and its rows, edge to edge.
  // An inbox's rows take what the stage leaves after the inboxes' gaps,
  // from 36 to 40 px; the merged list's fill the stage, up to 52 px.
  const accountRow = Math.max(36, Math.min(40, Math.floor((height - 2 * inboxGap - 3 * (headerHeight + 2)) / 9)));
  const listRow = Math.max(40, Math.min(52, Math.floor((height - headerHeight - 2) / rows.length)));
  const inboxWidth = Math.round(width * (width < 420 ? 0.74 : 0.66));
  const inboxHeight = headerHeight + 2 + 3 * accountRow;
  const gap = Math.floor((height - 3 * inboxHeight) / 2);
  // The three inboxes stand one above the other with a gap between,
  // staggered left and right, so they overlap a little sideways.
  const spots: [number, number][] = [
    [0, 0],
    [width - inboxWidth, inboxHeight + gap],
    [Math.round(width * 0.05), 2 * (inboxHeight + gap)],
  ];
  const listHeight = headerHeight + 2 + rows.length * listRow;
  const listY = Math.round((height - listHeight) / 2);
  const merged = state === "merged";

  inboxes.forEach((inbox, i) => {
    const [x, y] = spots[i] ?? [0, 0];
    inbox.style.width = `${inboxWidth}px`;
    inbox.style.height = `${inboxHeight}px`;
    inbox.style.zIndex = String(1 + i);
    // Merging, each inbox sinks a little into the list as it fades;
    // parting, it rises back first, before its rows arrive.
    if (merged) place(inbox, x, y + 10, 0, " scale(0.92)");
    else place(inbox, x, y, stagger(i, 90));
  });
  list.style.width = `${width}px`;
  list.style.height = `${listHeight}px`;
  place(list, 0, listY, merged ? 0 : 200);

  const cut = width - inboxWidth;
  const trim = (listRow - accountRow) / 2;
  // Rows start below an inbox's 1 px border and its header, whose
  // bottom border stays in view, and fill the inbox inside its border.
  const top = headerHeight + 1;
  const seen = [0, 0, 0];
  rows.forEach((row, i) => {
    const account = Number(row.dataset["account"]);
    const k = seen[account] ?? 0;
    seen[account] = k + 1;
    row.style.width = `${width - 2}px`;
    row.style.height = `${listRow}px`;
    if (merged) {
      // Top to bottom, each row a beat after the one above.
      place(row, 1, listY + top + i * listRow, stagger(i, 70));
      row.style.setProperty("--cut", "0px");
      row.style.setProperty("--trim", "0px");
      row.classList.toggle("last", i === rows.length - 1);
    } else {
      // Centred on its inbox's shorter row, and clipped to it. On the
      // first reveal a row only fades in, with its inbox.
      const [x, y] = spots[account] ?? [0, 0];
      const delay = revealing ? stagger(account, 90) : stagger(account, 120) + 60 + stagger(k, 50);
      place(row, x + 1, y + top + k * accountRow - trim, delay);
      row.style.setProperty("--cut", `${cut}px`);
      row.style.setProperty("--trim", `${trim}px`);
      row.classList.toggle("last", k === 2);
    }
    row.style.zIndex = String(10 + account);
  });
};

// instantly runs fn with transitions off, so what it places jumps.
const instantly = (fn: () => void) => {
  stage.classList.add("instant");
  fn();
  // Reading layout applies the new places while transitions are off.
  void stage.offsetWidth;
  stage.classList.remove("instant");
};

const go = (next: State) => {
  const from = state;
  state = next;
  if (next === "merged") mergedOnce = true;
  stage.dataset["state"] = next;
  for (const step of steps) step.toggleAttribute("data-current", step.dataset["step"] === next);
  layout(from === "hidden");
};

const running = () => !paused && onScreen && !document.hidden && !reduceMotion.matches;

// The fade's own timeout, apart from timer: schedule clears timer as the
// hero leaves the screen, which mid-fade would leave the scene faded out.
let fadeTimer: ReturnType<typeof setTimeout> | undefined;

// fadeTo changes the scene to next behind a fade out and in.
const fadeTo = (next: State) => {
  stage.classList.add("fading");
  clearTimeout(fadeTimer);
  fadeTimer = setTimeout(() => {
    instantly(() => go(next));
    stage.classList.remove("fading");
  }, 250);
};

// schedule queues the next move, or stops the loop where it is when it
// shouldn't run; a move already under way finishes.
const schedule = () => {
  clearTimeout(timer);
  timer = undefined;
  if (reduceMotion.matches) {
    if (state === "split" && onScreen && !document.hidden) timer = setTimeout(() => fadeTo("merged"), firstSplit);
    return;
  }
  if (!running()) return;
  timer = setTimeout(
    () => {
      go(following[state]);
      schedule();
    },
    state === "split" && !mergedOnce ? firstSplit : holds[state],
  );
};

const label = () => {
  toggle.classList.toggle("is-paused", paused);
  toggleText.textContent = paused ? "Play" : "Pause";
};

const settle = () => {
  toggle.hidden = reduceMotion.matches;
  stage.classList.remove("fading");
  if (reduceMotion.matches && state === "hidden") instantly(() => go("split"));
  schedule();
};

toggle.addEventListener("click", () => {
  paused = !paused;
  // Paused before it ever showed, the scene shows the list it leads to.
  if (paused && state === "hidden") instantly(() => go("merged"));
  label();
  schedule();
});
new IntersectionObserver((entries) => {
  onScreen = entries.some((entry) => entry.isIntersecting);
  schedule();
}).observe(stage);
document.addEventListener("visibilitychange", schedule);
reduceMotion.addEventListener("change", settle);
let resizeTimer: ReturnType<typeof setTimeout> | undefined;
new ResizeObserver(() => {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => instantly(() => layout()), 100);
}).observe(stage);

stage.classList.add("live");
instantly(() => go("hidden"));
label();
settle();
