import { byId, systemDark } from "./dom.ts";
import { syncFrameTheme } from "./frame-theme.ts";

// The theme follows the system until the toggle picks one, for this
// visit; the demo in its frame follows the pick.
const root = document.documentElement;
const toggle = byId<HTMLButtonElement>("theme");
const isDark = () => (root.dataset["theme"] ?? (systemDark.matches ? "dark" : "light")) === "dark";
const label = () => toggle.setAttribute("aria-label", isDark() ? "Use the light theme" : "Use the dark theme");
toggle.addEventListener("click", () => {
  root.dataset["theme"] = isDark() ? "light" : "dark";
  label();
  syncFrameTheme();
});
systemDark.addEventListener("change", label);
label();
