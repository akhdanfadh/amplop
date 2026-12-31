import { useEffect } from "react";
import { watchMaintenance } from "./transport";
import { isUpdating, useReadiness } from "./updating";

/**
 * useWatchMaintenance has the tab ask for the end of maintenance while the
 * session says the member is kept out (kept), which it can say before any
 * request is refused, e.g. on a page just loaded. reading is that the session
 * is being read again.
 */
export function useWatchMaintenance(kept: boolean, reading: boolean): void {
  // An update takes over from maintenance, and no read need be refused
  // afterwards to bring it back: the tab asks again once the update is over.
  const updating = isUpdating(useReadiness());
  // Not over a session that says the member is let in, or one being read again:
  // the tab would wait, under the banner, for an end that has come.
  useEffect(() => {
    if (kept && !reading && !updating) watchMaintenance();
  }, [kept, reading, updating]);
}
