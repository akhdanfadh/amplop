import { byId } from "./dom.ts";

// Copy: the quick start's commands, as the box shows them, as plain text.
// What it did shows beside it for 2 s; the button keeps its name.
const button = byId<HTMLButtonElement>("copy");
const status = byId("copy-status");
let clearTimer: ReturnType<typeof setTimeout> | undefined;
button.addEventListener("click", async () => {
  clearTimeout(clearTimer);
  let message: string;
  try {
    await navigator.clipboard.writeText(byId("cmd").textContent ?? "");
    message = "Copied";
  } catch {
    message = "Select and copy";
  }
  status.textContent = message;
  clearTimer = setTimeout(() => {
    status.textContent = "";
  }, 2000);
});
