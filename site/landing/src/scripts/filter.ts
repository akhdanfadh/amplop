import { byId, fold } from "./dom.ts";
import { holdPanel, naturalHeight } from "./panel.ts";

// One inbox: the account filter. The panel keeps the height of every
// row shown, and the list takes the height of the rows it shows.
const buttons = document.querySelectorAll<HTMLButtonElement>("[data-filter]");
const list = byId("filter-list");
const rows = [...list.children] as HTMLElement[];
const panel = list.closest<HTMLElement>(".viz");
const measure = panel
  ? holdPanel(
      panel,
      () => naturalHeight(panel),
      () => rows.every((row) => !row.hidden && !row.classList.contains("faded")),
    )
  : () => {};
for (const button of buttons) {
  button.addEventListener("click", () => {
    const filter = button.dataset["filter"];
    for (const other of buttons) other.setAttribute("aria-pressed", String(other === button));
    const show = new Map(rows.map((row) => [row, filter === "all" || row.dataset["account"] === filter]));
    // Settled with every row shown, its first state, the panel measures
    // again.
    void fold(list, show).then((done) => {
      if (done) measure();
    });
  });
}
