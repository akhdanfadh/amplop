import { onlineManager, type QueryClient, type QueryExecuteOptions } from "@tanstack/react-query";
import { keptSignedOut } from "./session-end";
import type { ApiError } from "./transport";
import { currentReadiness } from "./updating";

/**
 * cachedRead returns what options read, for a route's guard or loader: the
 * cached answer, unless a write, or a later read that failed, marked it
 * out of date, and then a fresh read, joining one already running. Offline
 * when it starts, while amplop updates or maintenance keeps the member out, or
 * on a page kept signed out (keptSignedOut), it returns the cached answer even
 * when marked. It throws the read's failure.
 *
 * DESIGN: guards and loaders read this one way (web/AGENTS.md "Reading
 * and writing data"), but where one says why, as readSession does. A
 * staleTime of Infinity, not "static": TanStack Query serves a "static"
 * answer even once it is marked out of date, which would draw a page from
 * what the member's own write just changed. Offline, though, a marked read
 * would wait for the connection, so the page shows what it has under the
 * offline banner instead of loading until then. While amplop updates, or
 * maintenance keeps the member out, transport would hold the read as long,
 * under that banner. Kept signed out, a marked read could only get a 401.
 * Three costs are accepted. A visit after a write waits for one request, so
 * a slow connection can show the loading view. A connection lost during the
 * read waits for its return. A read that began before the write and is still
 * running is joined, and draws its older answer. Each is reopened when a
 * member reports a page that hangs or shows what their own write just
 * changed.
 */
export function cachedRead<T>(
  client: QueryClient,
  options: QueryExecuteOptions<T, ApiError>,
): Promise<T> {
  return client.query({
    ...options,
    staleTime:
      onlineManager.isOnline() && !keptSignedOut() && currentReadiness() === "ready"
        ? Infinity
        : "static",
  });
}

/**
 * loadedFreshMs is how long a page counts what its loader just read as
 * fresh, so it does not send the same read again as it opens; anything
 * older it reads again then.
 */
export const loadedFreshMs = 5_000;

/**
 * cachedLoader returns the loader of a page that cannot draw without the
 * read options describe (web/AGENTS.md "Reading and writing data"): it
 * reads through cachedRead before the page draws, and throws a failure, a
 * 401 included, for the route's error view.
 */
export function cachedLoader<T>(
  options: () => QueryExecuteOptions<T, ApiError>,
): (match: { context: { queryClient: QueryClient } }) => Promise<T> {
  return ({ context }) => cachedRead(context.queryClient, options());
}
