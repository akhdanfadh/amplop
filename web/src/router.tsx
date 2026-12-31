// First: Zod's settings must apply to every schema the imports below create.
import "./zod-config";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createRouter, type RouterHistory } from "@tanstack/react-router";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import { retryOptions } from "@/api/retry";
import { NotFound, RouteError, RoutePending } from "@/components/route-states";
import { rereadSession, sessionFreshMs } from "@/api/session";
import { watchOtherTabs } from "@/api/other-tabs";
import { watchSessionEnd } from "@/api/session-end";
import { onAccountDataClear } from "@/api/account-data";
import { leaveMaintenance, watchReadiness } from "@/api/updating";
import { ComposeStore } from "@/features/mail/outgoing-messages/compose-store";
import { captureLinkSecret } from "@/lib/link-secret";
import { routeTree } from "./routeTree.gen";

// A load of up to 1 s keeps the page on screen; a slower one shows the pending
// view, and keeps it at least 500 ms, so it never flashes. The first load's
// delay is RoutePending's own. Both are the router's defaults, written here
// since buildRouter sets the least time to 0 for the first load, and has to put
// it back after.

const pendingAfterMs = 1000;
const pendingAtLeastMs = 500;

// Maintenance kept out the member who left, not whoever signs in here next.
// Here, not in api/updating.ts, which api/account-data.ts imports through
// api/write-options.ts.
void onAccountDataClear(leaveMaintenance);

/**
 * TanStack Start calls getRouter to create the app's router.
 */
export function getRouter(): ReturnType<typeof buildRouter> {
  // Before the router reads the address or any request starts, so a failed
  // request cannot leave a link's secret in the address bar.
  captureLinkSecret();
  return buildRouter();
}

/**
 * buildRouter returns the app's router with its query cache, compose
 * store, and its rules for an ended session and for other tabs, on history,
 * e.g. a test's memory history; without one the router makes the browser's.
 */
export function buildRouter(history?: RouterHistory) {
  const queryClient = new QueryClient({
    defaultOptions: retryOptions,
  });
  // A page that mounts just after its route guard read the session uses
  // that read instead of sending another.
  queryClient.setQueryDefaults(getGetCurrentSessionQueryKey(), { staleTime: sessionFreshMs });

  const router = createRouter({
    routeTree,
    history,
    context: {
      queryClient,
      compose: new ComposeStore(),
      openStartPage: () => window.location.replace("/"),
    },
    defaultPendingMs: pendingAfterMs,
    // NOTE: on the first load TanStack shows a pending page's view at once,
    // without defaultPendingMs, and holds it defaultPendingMinMs from then
    // (router-core, offerPending), which would hold a spinner on every
    // visit. The first load is one loading period with the setup check's:
    // nothing holds it, and RoutePending hides itself for 300 ms then.
    defaultPendingMinMs: 0,
    defaultPendingComponent: RoutePending,
    // A visit back waits for the page's loader, so a read marked out of date
    // (cachedRead) is read again before the page draws; a read not marked
    // answers from the cache at once. The default, "background", would draw
    // the page from the old answer meanwhile.
    defaultStaleReloadMode: "blocking",
    // A visit after a preload, e.g. a conversation's on hover, runs the
    // loaders again instead of taking the preload's result for 30 s, so the
    // query cache decides what is fresh (TanStack Router's advice when an
    // external cache holds the data).
    defaultPreloadStaleTime: 0,
    defaultErrorComponent: RouteError,
    defaultNotFoundComponent: NotFound,
    // Gives every component the query cache, e.g. for useGetHealth().
    Wrap: ({ children }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    ),
  });

  // One rule for every 401 amplop itself gives a signed-in page, for the
  // app's life.
  watchSessionEnd(queryClient, router);
  // And one for what failed while amplop updated. Once maintenance has ended, it
  // reads the session again, which says so to the page.
  watchReadiness(queryClient, router, () => void rereadSession(queryClient));
  // And one for what the browser's other tabs do to the session.
  watchOtherTabs(queryClient, router);

  // After the first load, a slow page keeps its view at least 500 ms.
  const unsubscribe = router.subscribe("onResolved", () => {
    unsubscribe();
    router.update({ ...router.options, defaultPendingMinMs: pendingAtLeastMs });
  });
  return router;
}

declare module "@tanstack/react-router" {
  /**
   * HistoryState is what one page hands the next without putting it in the
   * address, where it would reach history, copied links, and server logs.
   */
  interface HistoryState {
    /**
     * Set as an open page opens sign-in because its session ended, for
     * sign-in to say so.
     */
    sessionEnded?: boolean;
    /**
     * The email of an account just created, for sign-in to fill in.
     */
    registeredEmail?: string;
    /**
     * The email of an account whose password was just reset, for sign-in
     * to fill in.
     */
    passwordResetEmail?: string;
    /**
     * The email of an account whose password sign-in refused as expired,
     * for the page that sends the link to fill in.
     */
    passwordExpiredEmail?: string;
    /**
     * What sign-in's email field held as "Forgot password?" was pressed,
     * for that page to fill in.
     */
    forgotPasswordEmail?: string;
    /**
     * A conversation opened from its list's row, so the entry before it
     * is that list.
     */
    fromList?: boolean;
    /**
     * What the two-factor page just changed, for Security to report.
     */
    twoFactorChange?: "on" | "off" | "canceled";
    /**
     * The entry the compose window added on a phone, by its message's id,
     * so Back closes the window.
     */
    composeWindow?: string;
  }
}
