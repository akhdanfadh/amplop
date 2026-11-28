import { byId, systemDark } from "./dom.ts";

// The theme follows the system until the toggle picks one, for this
// visit.
const root = document.documentElement;
const toggle = byId<HTMLButtonElement>("theme");
const isDark = () => (root.dataset["theme"] ?? (systemDark.matches ? "dark" : "light")) === "dark";
const label = () => toggle.setAttribute("aria-label", isDark() ? "Use the light theme" : "Use the dark theme");
toggle.addEventListener("click", () => {
  root.dataset["theme"] = isDark() ? "light" : "dark";
  label();
});
systemDark.addEventListener("change", label);
label();
