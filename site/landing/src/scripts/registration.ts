import { byId, swap } from "./dom.ts";

// Yours to run: registration opens and closes.
let open = false;
byId<HTMLButtonElement>("reg-toggle").addEventListener("click", () => {
  open = !open;
  swap(byId("reg-state"), open ? 1 : 0);
  swap(byId("reg-label"), open ? 1 : 0);
});
