import { hashKey, type QueryClient, type UseQueryResult } from "@tanstack/react-query";
import { cachedRead } from "./cached-read";
import {
  getGetCurrentSessionQueryKey,
  getGetCurrentSessionQueryOptions,
  getGetTOTPStatusQueryKey,
  getListSessionsQueryKey,
  useGetCurrentSession,
} from "@/api/generated/amplop";
import type { CurrentSession, ResponseCurrentSession } from "@/api/generated/model";
import { ApiError, saysSessionEnded } from "./transport";

/**
 * A session read this recent counts as fresh: a page that mounts right
 * after its route guard read the session uses that read instead of
 * sending another for nothing.
 */
export const sessionFreshMs = 5_000;

/**
 * isSessionEnded reports whether err is a request's 401 from amplop itself
 * (saysSessionEnded): the browser has no session, on a signed-in page because
 * it ended (the root AGENTS.md, "API contract"). Any other 401 is an ordinary
 * failure, e.g. a proxy's, or a sign-in's own after a wrong password, which
 * its problem type tells.
 */
export function isSessionEnded(err: unknown): boolean {
  return err instanceof ApiError && saysSessionEnded(err);
}

/**
 * readSession returns the signed-in member's session for the guard of a page
 * opened from outside the signed-in app: the cached one when a page has read
 * it and nothing marked it out of date, e.g. a write or another tab's news,
 * else a fresh read. Returns undefined when the browser has no session
 * (amplop's own 401), and throws any other failure, having dropped the cached
 * session when the request failed.
 *
 * DESIGN: not through cachedRead, which answers with a marked session while
 * amplop updates or the browser is offline. Such a session may be of the
 * member before, whose mail the tab still holds: the guard waits for the read
 * instead, offline under "Loading..." until the connection is back.
 *
 * A cached session can be older than its cookie, e.g. one another tab signed
 * out. The guard lets the page draw; the page's own read then gets the 401,
 * and the session-end rule (watchSessionEnd) acts on it.
 */
export async function readSession(client: QueryClient): Promise<CurrentSession | undefined> {
  const options = getGetCurrentSessionQueryOptions();
  try {
    return await sessionOf(client.query({ ...options, staleTime: Infinity }));
  } catch (err) {
    // Try again on the page that says so runs the guard as a step inside the
    // app, whose heldSession would fall back on a session that this read could
    // not confirm. Only a request's failure: a cancelled read gave way to a
    // newer one, whose answer stays.
    if (err instanceof ApiError) client.removeQueries({ queryKey: options.queryKey, exact: true });
    throw err;
  }
}

/**
 * heldSession returns the session for the guard of the signed-in app while
 * the app is open: the one cachedRead finds, else, where that finds none or
 * fails, the one still cached. It returns undefined when there is neither,
 * and throws a failure that leaves none.
 *
 * DESIGN: the compose window is drawn under this guard, so turning away
 * drops an unsent message without a question. While the app is open, an
 * ended session with nothing held is out of the cache before this read
 * answers (watchSessionEnd runs inside the failing request), so one still
 * cached is of a page that stays. Asked from outside, e.g. from
 * /verify-email, it would open the app for a member who is signed out.
 */
export async function heldSession(client: QueryClient): Promise<CurrentSession | undefined> {
  const cached = () =>
    client.getQueryData<ResponseCurrentSession>(getGetCurrentSessionQueryKey())?.data;
  try {
    return (await sessionOf(cachedRead(client, getGetCurrentSessionQueryOptions()))) ?? cached();
  } catch (err) {
    const session = cached();
    if (session) return session;
    throw err;
  }
}

/**
 * sessionOf returns the session that read answers, or undefined where the
 * browser has none. It throws any other failure.
 */
async function sessionOf(
  read: Promise<ResponseCurrentSession>,
): Promise<CurrentSession | undefined> {
  try {
    return (await read).data;
  } catch (err) {
    if (isSessionEnded(err)) return undefined;
    throw err;
  }
}

/**
 * rereadSession marks what the app read about the session out of date, and
 * whatever failed to load, e.g. while the member was signed out, so what is
 * on screen is read again.
 */
export function rereadSession(client: QueryClient): Promise<void> {
  const keys = new Set(sessionKeys.map((key) => hashKey(key)));
  return client.invalidateQueries({
    predicate: (query) => query.state.status === "error" || keys.has(query.queryHash),
  });
}

/**
 * useSignedInSession returns the signed-in member's session as the cache
 * holds it, or undefined, for parts of the frame that only show who is
 * signed in, e.g. the member menu. It never reads the server itself: the
 * guard and the pages keep the session current, and a read each time the
 * drawer opens would make the page re-check the session.
 */
export function useSignedInSession(): CurrentSession | undefined {
  return useGetCurrentSession({
    query: { refetchOnMount: false, refetchOnWindowFocus: false, refetchOnReconnect: false },
  }).data?.data;
}

/**
 * useLiveSession returns the signed-in member's session as the server last
 * gave it, or undefined, for what must notice a change while it is open, e.g.
 * the end of maintenance: it reads the session again when the window regains
 * focus. It adds no request as the page draws: the guard has read the session
 * by then.
 */
export function useLiveSession(): CurrentSession | undefined {
  return useLiveSessionRead().data?.data;
}

/**
 * useLiveSessionRead returns useLiveSession's read itself, for what must also
 * know whether it is under way.
 */
export function useLiveSessionRead(): Pick<
  UseQueryResult<ResponseCurrentSession, ApiError>,
  "data" | "isFetching"
> {
  return useGetCurrentSession({ query: { refetchOnMount: false, refetchOnReconnect: false } });
}

/**
 * The reads that describe a session rather than the member's data: the
 * session itself, its two-factor status, and the browsers signed in.
 */
const sessionKeys = [
  getGetCurrentSessionQueryKey(),
  getGetTOTPStatusQueryKey(),
  getListSessionsQueryKey(),
];

/**
 * resetSession drops what the app read about a session whose cookie was just
 * replaced for the same member, e.g. as two-factor authentication turns on,
 * and reads it again where a page shows it; the guards then read the new
 * session. It returns once those reads are done.
 *
 * DESIGN: the member is the same, so the rest of their data stays, mail's
 * collections included, which refresh only a list's newest page, on their own
 * timer. A new read that describes the session joins sessionKeys.
 */
export async function resetSession(client: QueryClient): Promise<void> {
  await Promise.all(sessionKeys.map((queryKey) => client.resetQueries({ queryKey, exact: true })));
}
