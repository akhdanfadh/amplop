import { setupWorker } from "msw/browser";
import { keepDownloadsInTab } from "./downloads";
import { handlers } from "./handlers";

// The session key that marks a reload startFakeApi made, so it makes one
// at most in a row.
const reloadedKey = "amplop-demo:reloaded-for-worker";

// startFakeApi starts MSW's service worker, which hands every API call of
// this page to the fake in this folder, and resolves once it answers. A
// page the worker does not control is loaded again instead, and the
// promise never resolves, so the app does not start on it.
export async function startFakeApi(): Promise<void> {
  keepDownloadsInTab();
  await setupWorker(...handlers).start({
    serviceWorker: {
      url: `${import.meta.env.BASE_URL}mockServiceWorker.js`,
      // The message body frames load from /api/ addresses, outside the
      // demo's folder; only a worker whose scope holds them answers them.
      // The worker's file allows it with Service-Worker-Allowed (_headers).
      options: { scope: "/" },
    },
    // MSW logs every answer otherwise.
    quiet: true,
    // The app's own files, and the fake's files in files/, load as usual.
    onUnhandledFrame: "bypass",
  });

  // NOTE: MSW's worker unregisters itself when the last page using it
  // closes, e.g. as the tab leaves /demo/ for the landing page. The
  // landing page still loads under the worker, but its demo frame loads
  // while the registration is going away, so nothing controls it; MSW
  // finds no registration, so it skips its own reload for an
  // uncontrolled page and registers the worker again. That keeps the
  // active worker, which takes no page it did not control, so the
  // frame's API calls go to the network. Loaded again, the page is
  // controlled.
  if (navigator.serviceWorker.controller) {
    forgetReload();
    return;
  }
  if (reloadOnce()) await new Promise<never>(() => {});
}

// reloadOnce reloads the page and returns true, unless it reloaded the
// last time already, or the session cannot record that it did.
function reloadOnce(): boolean {
  try {
    if (sessionStorage.getItem(reloadedKey)) return false;
    sessionStorage.setItem(reloadedKey, "1");
  } catch {
    // Without a record, a reload could repeat forever.
    return false;
  }
  location.reload();
  return true;
}

// forgetReload clears the record of a reload once a page is controlled,
// so a later uncontrolled load may reload again.
function forgetReload(): void {
  try {
    sessionStorage.removeItem(reloadedKey);
  } catch {
    // Nothing was recorded.
  }
}
