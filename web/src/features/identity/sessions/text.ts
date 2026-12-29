import type { ListedSession, ProblemType } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { countOf, formatCount } from "@/lib/count";

const notFound = 404;
const minuteSeconds = 60;
const hourSeconds = 60 * minuteSeconds;
const sessionNotFoundType: ProblemType = "/api/v0/problems/session-not-found";

/**
 * browserName names a session by its browser and operating system, when known.
 */
export function browserName(session: Pick<ListedSession, "browser" | "os">): string {
  const browser = session.browser.trim() || "Unknown browser";
  const os = session.os.trim();
  return os ? `${browser} on ${os}` : browser;
}

/**
 * recentlyActive says that a session was used within the last delaySeconds, by
 * which lastActiveAt can be behind. It returns undefined where lastActiveAt is
 * older; the last use can then be up to delaySeconds later than it says.
 */
export function recentlyActive(
  lastActiveAt: string,
  now: number,
  delaySeconds: number,
): string | undefined {
  if (now - Date.parse(lastActiveAt) >= delaySeconds * 1000) return undefined;
  return `Active in the last ${span(delaySeconds)}`;
}

/**
 * span words seconds after "the last", e.g. "hour", "2 hours", "45 minutes".
 */
function span(seconds: number): string {
  const [size, unit] =
    seconds % hourSeconds === 0 ? [hourSeconds, "hour"] : [minuteSeconds, "minute"];
  const count = Math.ceil(seconds / size);
  return count === 1 ? unit : countOf(count, unit, `${unit}s`);
}

/**
 * endMessage describes a failed sign-out of one browser, when named, or of all others.
 */
export function endMessage(err: ApiError, name?: string): string {
  // Only the API's own 404 says the session is gone; a missing route says nothing.
  if (name && err.status === notFound && err.problem?.type === sessionNotFoundType)
    return `${name} was already signed out.`;
  // The list is read again after every try. Two of its rows can share a name,
  // so the advice for one tells the member to look for the row they pressed.
  return failureMessage(
    err,
    name
      ? `${name} might still be signed in. If the one you signed out is still in the list, try again.`
      : "Other browsers might still be signed in. If any are still in the list, try again.",
  );
}

/**
 * endedOthersMessage reports how many other browsers a sign-out ended.
 */
export function endedOthersMessage(ended: number): string {
  if (ended === 0) return "No other browsers were signed in.";
  return `Signed out of ${ended} other ${ended === 1 ? "browser" : "browsers"}.`;
}

/**
 * fullMessage says that the account has max signed-in browsers, all it can
 * have, and what the next sign-in does.
 */
export function fullMessage(max: number): string {
  return `You have ${formatCount(max)} signed-in browsers, the most an account can have. Each new sign-in signs out the one used longest ago.`;
}

// Security's signed-in browsers section: its heading, what it is for, and
// what signing out cannot do.

export const sessionsTitle = "Signed-in browsers";
export const sessionsAbout = "The browsers signed in to your account.";
export const signOutLimit =
  "Signing out a browser doesn't stop someone who knows your password from signing in.";
