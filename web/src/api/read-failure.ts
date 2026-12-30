import { useCallback, useState } from "react";
import type { FetchStatus, UseQueryResult } from "@tanstack/react-query";

/**
 * Retrying says whether a failed read is tried again: false while it is
 * not, "running" while the new read runs, and "paused" while it waits for
 * the connection or, in a hidden tab, for the tab to show, which nobody sees.
 */
export type Retrying = false | "running" | "paused";

/**
 * ReadFailure is a read's failure as a page shows it: error, null while
 * there is none; retry, which reads again; and retrying, how that goes.
 */
export type ReadFailure<E> = { error: E | null; retrying: Retrying; retry: () => void };

/**
 * useReadFailure returns read's failure, kept until a new read answers, so
 * Try again stays in the page and keeps focus while it runs.
 *
 * NOTE: TanStack Query keeps an error only beside data: a read that has
 * none is "pending", with no error, as soon as it runs again, or has the
 * placeholder data it was given. That is from its source (query-core,
 * fetchState and queryObserver); its docs do not say it.
 */
export function useReadFailure<E>(
  read: Pick<
    UseQueryResult<unknown, E>,
    "error" | "errorUpdatedAt" | "isPending" | "isPlaceholderData" | "fetchStatus" | "refetch"
  >,
): ReadFailure<E> {
  const [last, setLast] = useState({ error: read.error, at: read.errorUpdatedAt });
  if (read.error !== null && read.errorUpdatedAt !== last.at)
    setLast({ error: read.error, at: read.errorUpdatedAt });

  // The time tells one read's failure from another's, e.g. once the member
  // opens the next conversation.
  const again = read.isPending || read.isPlaceholderData;
  const kept = again && read.errorUpdatedAt === last.at ? last.error : null;
  const error = read.error ?? kept;
  const { refetch } = read;
  const retry = useCallback(() => void refetch(), [refetch]);
  return {
    error,
    // fetchStatus is read only beside an error: TanStack Query renders a
    // page again as each field it reads changes, so every page without one
    // would render at each poll, e.g. the Outbox's.
    retrying: error !== null && retryingOf(read.fetchStatus),
    retry,
  };
}

/**
 * joinFailures returns the failure of two reads that one Try again runs:
 * first's error, or else second's, and a retry that reads again each that
 * failed. It runs while either does, also while the other waits.
 */
export function joinFailures<E>(first: ReadFailure<E>, second: ReadFailure<E>): ReadFailure<E> {
  const both = new Set([first.retrying, second.retrying]);
  return {
    error: first.error ?? second.error,
    retrying: both.has("running") ? "running" : both.has("paused") && "paused",
    retry: () => {
      if (first.error) first.retry();
      if (second.error) second.retry();
    },
  };
}

function retryingOf(fetchStatus: FetchStatus): Retrying {
  if (fetchStatus === "idle") return false;
  return fetchStatus === "paused" ? "paused" : "running";
}
