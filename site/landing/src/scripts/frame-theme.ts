import { byId } from "./dom.ts";

// Whether the visitor has picked a theme in the demo's own settings since
// it last loaded.
let pickedInDemo = false;

// syncFrameTheme gives the demo the theme the toggle picked, as the app's
// own applyTheme (web/src/lib/theme.ts) would: its class dark on <html>.
// Without a pick, before the demo has loaded, or once the visitor has
// picked a theme in the demo itself, it does nothing.
//
// DESIGN: the pick goes to the demo's page, never to its stored choice,
// so the demo opened on its own keeps the visitor's own theme, and
// without a pick the demo follows the system by itself. So the demo's
// own theme menu keeps showing its stored choice, e.g. System, while it
// shows the page's pick.
export function syncFrameTheme(): void {
  const theme = document.documentElement.dataset["theme"];
  const frame = byId<HTMLIFrameElement>("demo-frame");
  const root = frame.contentDocument?.documentElement;
  const view = frame.contentWindow;
  if (!theme || pickedInDemo || !root || !view || root.classList.contains("dark") === (theme === "dark")) return;

  // 1. Set the app's transitions to zero (its data-theme-switching), so
  // nothing fades from one theme to the other.
  root.dataset["themeSwitching"] = "";

  // 2. Switch the class and restyle the demo at once, while every
  // duration is zero.
  root.classList.toggle("dark", theme === "dark");
  // Reading a computed style restyles the page now, the moment
  // transitions start from.
  void view.getComputedStyle(root).color;

  // 3. Let transitions run again.
  delete root.dataset["themeSwitching"];
}

// watchFrameTheme puts the demo, just loaded, on the picked theme, and
// puts it back whenever the app sets the class itself, until the visitor
// picks a theme in the demo's own settings: that choice then holds until
// the demo loads again.
// NOTE: the app's theme script runs again once the app starts, after the
// frame's load, and sets the class from the stored choice or the system;
// so the class is watched, not set once.
export function watchFrameTheme(): void {
  pickedInDemo = false;
  syncFrameTheme();
  const frame = byId<HTMLIFrameElement>("demo-frame");
  const root = frame.contentDocument?.documentElement;
  const view = frame.contentWindow as (Window & typeof globalThis) | null;
  if (!root || !view) return;
  const watch = new view.MutationObserver(syncFrameTheme);
  watch.observe(root, { attributes: true, attributeFilter: ["class"] });
  // The app's storeTheme sends this as the visitor picks a theme, right
  // after it sets the class; disconnecting drops that change unread.
  view.addEventListener(
    "amplop-theme-change",
    () => {
      pickedInDemo = true;
      watch.disconnect();
    },
    { once: true },
  );
}
