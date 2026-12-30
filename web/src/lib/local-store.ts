import { themeKey } from "./theme";

/**
 * The localStorage key that holds whether the sidebar is open, "true" or
 * "false"; absent means open.
 */
export const sidebarOpenKey = "amplop-sidebar-open";

/**
 * The values that belong to this browser rather than to whoever signs in,
 * so they outlive a session: its theme and whether the sidebar is open.
 */
const browserKeys: ReadonlySet<string> = new Set([themeKey, sidebarOpenKey]);

// localStore is this browser's localStorage and tabStore this tab's
// sessionStorage, each for values replaced whole, e.g. the sidebar's collapsed
// state; web/AGENTS.md, "Kept in the browser", says what may be kept and which
// way. A browser can refuse storage (a private window, a full quota, a blocked
// site); then a read finds nothing and a write is dropped, so the layout starts
// from its defaults.

export const localStore = keptIn(() => localStorage);
export const tabStore = keptIn(() => sessionStorage);

/**
 * keptIn returns the storage open returns, whose refusals it swallows. A browser
 * can refuse already as the storage is named, so open runs inside each call.
 */
function keptIn(open: () => Storage): Pick<Storage, "getItem" | "setItem" | "removeItem"> {
  return {
    getItem(key) {
      try {
        return open().getItem(key);
      } catch {
        return null;
      }
    },
    setItem(key, value) {
      try {
        open().setItem(key, value);
      } catch {
        // Dropped: see above.
      }
    },
    removeItem(key) {
      try {
        open().removeItem(key);
      } catch {
        // Dropped: see above.
      }
    },
  };
}

/**
 * forgetMemberValues removes every amplop- key from localStorage and this
 * tab's sessionStorage but the browser's own (browserKeys), e.g. as a member
 * signs out. A storage the browser refuses holds nothing to remove.
 *
 * DESIGN: a value is the member's unless browserKeys names it, so one left
 * out ends with the session: the next member finds a preference reset,
 * never the last member's data.
 */
export function forgetMemberValues(): void {
  forgetIn(() => localStorage);
  forgetIn(() => sessionStorage);
}

/**
 * forgetIn removes the member's amplop- keys from the storage open returns.
 */
function forgetIn(open: () => Storage): void {
  try {
    const storage = open();
    const keys = Array.from({ length: storage.length }, (_, index) => storage.key(index));
    for (const key of keys) {
      if (key?.startsWith("amplop-") && !browserKeys.has(key)) storage.removeItem(key);
    }
  } catch {
    // Refused, or no window, as in a unit test: nothing is kept there.
  }
}
