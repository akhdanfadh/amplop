import { hashKey, type QueryClient } from "@tanstack/react-query";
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
 * sending another, which would show "Checking if you're signed in..." for
 * nothing.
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
 * readSession returns the signed-in member's session for a route guard,
 * read through cachedRead: the cached one when a page has read it and
 * nothing marked it out of date, e.g. a write or a later read that failed,
 * else a fresh read. Returns undefined when the browser has no session
 * (amplop's own 401), and throws any other failure.
 *
 * DESIGN: a cached session can be older than its cookie, e.g. one another
 * tab signed out. The guard lets the page draw; the page's own read then
 * gets the 401, and the session-end rule (watchSessionEnd) acts on it.
 */
export async function readSession(client: QueryClient): Promise<CurrentSession | undefined> {
  try {
    const response = await cachedRead(client, getGetCurrentSessionQueryOptions());
    return response.data;
  } catch (err) {
    if (isSessionEnded(err)) return undefined;
    throw err;
  }
}

/**
 * heldSession returns the session for the guard of the signed-in app while
 * the app is open: as readSession reads it, else, where that finds none or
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
    return (await readSession(client)) ?? cached();
  } catch (err) {
    const session = cached();
    if (session) return session;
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
 * timer. A read the old session was refused, e.g. an administrator's before
 * two-factor authentication, is read again as its page mounts (TanStack
 * Query's retryOnMount). A new read that describes the session joins
 * sessionKeys.
 */
export async function resetSession(client: QueryClient): Promise<void> {
  await Promise.all(sessionKeys.map((queryKey) => client.resetQueries({ queryKey, exact: true })));
}
