import type { UseMutationOptions } from "@tanstack/react-query";
import type * as generated from "./generated/amplop";
import { retryDelay, shouldRetry } from "./retry";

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
] satisfies Operation[]);

/**
 * writeOptions returns the options of operation's generated write with its
 * retry: an idempotent write repeats the failures a read repeats, with the
 * same waits; any other write is sent once. Either way, a write is sent
 * while the browser reports itself offline, so it never waits for a
 * reconnection to go out later. It throws when options sets the retry
 * itself. Orval calls it in every generated write (orval.config.ts).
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
    ? { retry: shouldRetry, retryDelay }
    : { retry: false as const };
  return { ...options, ...retry, networkMode: "always" };
}
