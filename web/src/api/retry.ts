import type { DefaultOptions } from "@tanstack/react-query";
import { retryAfterDelay } from "./retry-after";
import { ApiError } from "./transport";
import { saysUpdating } from "./updating";

const httpStatus = {
  firstSuccess: 200,
  lastSuccess: 299,
  requestTimeout: 408,
  tooManyRequests: 429,
  badGateway: 502,
  unavailable: 503,
  gatewayTimeout: 504,
};
const transientStatuses = new Set([
  httpStatus.requestTimeout,
  httpStatus.tooManyRequests,
  httpStatus.badGateway,
  httpStatus.unavailable,
  httpStatus.gatewayTimeout,
]);
const maxRetries = 2;
const baseDelayMs = 1_000;
const maxDelayMs = 5_000;

/**
 * Query owns retries. A generated write gets its own from writeOptions;
 * these defaults hold any other mutation to the same care: sent once, and
 * never queued until a reconnection.
 */
export const retryOptions = {
  queries: { retry: shouldRetry, retryDelay },
  mutations: { retry: false, networkMode: "always" },
} satisfies DefaultOptions;

/**
 * shouldRetry says whether to try a read, or an idempotent write, again
 * after failures: only recognized temporary failures qualify.
 */
export function shouldRetry(failures: number, err: unknown): boolean {
  if (failures >= maxRetries || !(err instanceof ApiError)) return false;
  // An idempotent write's refusal, for which transport has waited already: each
  // further try would wait as long again. The update may not show then, which
  // stops a retry by itself (writeOptions): two copies behind a proxy can
  // disagree. One whose earlier try was lost fails with that try's error in
  // place of the refusal (keepingLost), so it does wait twice. A read through
  // Query never gets a refusal, as transport holds it.
  if (saysUpdating(err)) return false;
  // Repeating the same waiting limit does not help a consistently slow response.
  if (err.kind === "timeout") return false;
  if (err.kind === "response") return false;
  if (retryDelay(failures, err) > maxDelayMs) return false;

  const { status } = err;
  if (status === undefined) return err.kind === "network";
  if (transientStatuses.has(status)) return true;

  // An interrupted success can qualify; a rejected HTTP status keeps its meaning.
  return (
    err.kind === "network" && status >= httpStatus.firstSuccess && status <= httpStatus.lastSuccess
  );
}

/**
 * retryDelay returns how long to wait before the next try after failures.
 * Keep normal backoff as a minimum; never shorten the server's requested delay.
 */
export function retryDelay(failures: number, err: unknown): number {
  const normal = baseDelayMs * 2 ** failures;
  if (!(err instanceof ApiError)) return normal;
  if (err.status !== httpStatus.tooManyRequests && err.status !== httpStatus.unavailable)
    return normal;

  return Math.max(normal, retryAfterDelay(err.retryAfter) ?? 0);
}
