import type { ListedSession, ProblemType } from "@/api/generated/model";
import { failureMessage, uncertainOutcome } from "@/api/problem";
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
 * alreadyEnded reports whether signing out one browser failed because its
 * session is gone. Only the API's own 404 says so; a missing route says nothing.
 */
export function alreadyEnded(err: ApiError): boolean {
  return err.status === notFound && err.problem?.type === sessionNotFoundType;
}

/**
 * endMessage describes a failed sign-out of the browser called name, or of all
 * others without one. stillListed says that a list read since the press still
 * names it, or another one: after a lost answer that settles what the press did.
 */
export function endMessage(
  err: ApiError,
  { stillListed, name }: { stillListed: boolean; name?: string },
): string {
  if (stillListed && uncertainOutcome(err))
    return name
      ? `${name} is still signed in. Try again.`
      : "Other browsers are still signed in. Try again.";
  return failureMessage(
    err,
    name
      ? `${name} might still be signed in. Try again.`
      : "Other browsers might still be signed in. Try again.",
  );
}

/**
 * fullMessage says that the account has max signed-in browsers, all it can
 * have, and what the next sign-in does.
 */
export function fullMessage(max: number): string {
  return `You have ${formatCount(max)} signed-in browsers, the most an account can have. Each new sign-in signs out the one used longest ago.`;
}
