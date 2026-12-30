import type { MutationFunction, UseMutationOptions } from "@tanstack/react-query";
import type * as generated from "./generated/amplop";
import { uncertainOutcome } from "./problem";
import { retryDelay, shouldRetry } from "./retry";
import { ApiError } from "./transport";
import { currentReadiness, isShown, orShown, saysUpdating } from "./updating";

/**
 * An operation's ID, as the generated client names its function.
 */
type Operation = keyof typeof generated;

/**
 * idempotentWrites are the writes the contract marks x-idempotent, whose
 * repeat saves nothing new and answers with what the first saved.
 * write-options.test.ts holds this list to the contract, which is too
 * large to ship to the browser.
 */
export const idempotentWrites: ReadonlySet<string> = new Set<string>([
  "sendMessage",
  "replyToMessage",
  "sendMessageAgain",
  "dismissOutgoingMessage",
  "stopTOTPOffer",
] satisfies Operation[]);

/**
 * waitedWrites are the writes whose wait for their callbacks another rule
 * rests on, so it is not cut short while amplop updates. A Sign out's look at
 * the session is part of its wait: watchSessionEnd leaves the look's 401 to
 * it, and a second Sign out is refused meanwhile. The look has its own limit.
 */
export const waitedWrites: ReadonlySet<string> = new Set<string>([
  "deleteCurrentSession",
] satisfies Operation[]);

/**
 * Each idempotent write's latest try whose outcome is unknown, by the context
 * Query passes to the write's function, which a write without variables gets
 * too.
 *
 * NOTE: Query makes one context object per press and passes it to each try, and
 * takes each try's function from the options of the latest render, so this sits
 * at module level (from its source, query-core's mutation.ts).
 * In write-options.test.ts, "fails with a lost first try's error" fails if the
 * tries of a press no longer share it, or if a render loses it, and "starts a
 * second press without the try the first one lost" if two presses share it.
 */
const lostTries = new WeakMap<object, ApiError>();

/**
 * writeOptions returns the options of operation's generated write with its
 * retry: an idempotent write repeats the failures a read repeats, with the
 * same waits, until amplop's update shows, since a repeat would then only be
 * refused; any other write is sent once. Either way, a write is sent while
 * the browser reports itself offline, so it never waits for a reconnection to
 * go out later. It waits for what its callbacks return, e.g. a reread, only
 * until amplop's update shows (untilShown), but for waitedWrites. It throws
 * when options sets the retry itself. Orval calls it in every generated write
 * (orval.config.ts).
 */
export function writeOptions<TData, TError, TVariables, TContext>(
  options: UseMutationOptions<TData, TError, TVariables, TContext>,
  _: { url: string },
  { operationId }: { operationId: string; operationName: string },
): UseMutationOptions<TData, TError, TVariables, TContext> {
  // A call's own retry would repeat a write its server may apply twice.
  if ("retry" in options || "retryDelay" in options || "networkMode" in options) {
    throw new Error(
      `${operationId}: a write's retry comes from the contract's x-idempotent, not from its call.`,
    );
  }
  const retry = idempotentWrites.has(operationId)
    ? {
        retry: (failures: number, err: TError) =>
          !isShown(currentReadiness()) && shouldRetry(failures, err),
        retryDelay,
        mutationFn: options.mutationFn && keepingLost(options.mutationFn),
      }
    : { retry: false as const };
  const limited = waitedWrites.has(operationId) ? {} : untilShown(options);
  return { ...options, ...limited, ...retry, networkMode: "always" };
}

/**
 * keepingLost returns mutationFn, which throws a lost try's error in place of
 * a later try's `updating` refusal.
 *
 * DESIGN: the refusal says that nothing was changed, which is true of its own
 * try alone: an earlier one, lost as the old copy stopped, may have saved.
 */
function keepingLost<TData, TVariables>(
  mutationFn: MutationFunction<TData, TVariables>,
): MutationFunction<TData, TVariables> {
  return async (variables, context) => {
    try {
      return await mutationFn(variables, context);
    } catch (err) {
      if (!(err instanceof ApiError)) throw err;
      const lost = lostTries.get(context);
      if (lost && saysUpdating(err)) throw lost;
      if (uncertainOutcome(err)) lostTries.set(context, err);
      throw err;
    }
  };
}

/**
 * untilShown returns options' callbacks, each run whole, where the write
 * stops waiting for one once amplop's update shows.
 *
 * DESIGN: a reread is held until amplop is ready, so a button that waits for
 * one would stand for the whole update, also after a write that worked. Once
 * the state shows, code after mutateAsync runs before a callback is done, so
 * it must not read what a callback stores.
 */
function untilShown<TData, TError, TVariables, TContext>({
  onSuccess,
  onError,
  onSettled,
}: UseMutationOptions<TData, TError, TVariables, TContext>): Pick<
  UseMutationOptions<TData, TError, TVariables, TContext>,
  "onSuccess" | "onError" | "onSettled"
> {
  return {
    onSuccess: onSuccess && ((...args) => bounded(onSuccess(...args))),
    onError: onError && ((...args) => bounded(onError(...args))),
    onSettled: onSettled && ((...args) => bounded(onSettled(...args))),
  };
}

/**
 * bounded returns what the write waits for of a callback's result.
 */
function bounded(result: unknown): unknown {
  return result instanceof Promise ? orShown(result) : result;
}
