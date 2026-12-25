import { useCallback, useState } from "react";
import type { UseQueryResult } from "@tanstack/react-query";

/**
 * ReadFailure is a read's failure as a page shows it: error, null while
 * there is none; retry, which reads again; and retrying, true while a new
 * read runs or waits for the connection.
 */
export type ReadFailure<E> = { error: E | null; retrying: boolean; retry: () => void };

/**
 * useReadFailure returns read's failure, kept until a new read answers, so
 * Try again stays in the page and keeps focus while it runs.
 *
 * NOTE: TanStack Query keeps an error only beside data: a read that has
 * none is "pending", with no error, as soon as it runs again. That is from
 * its source (query-core, fetchState); its docs do not say it.
 */
export function useReadFailure<E>(
  read: Pick<
    UseQueryResult<unknown, E>,
    "error" | "errorUpdatedAt" | "isPending" | "fetchStatus" | "refetch"
  >,
): ReadFailure<E> {
  const [last, setLast] = useState({ error: read.error, at: read.errorUpdatedAt });
  if (read.error !== null && read.errorUpdatedAt !== last.at)
    setLast({ error: read.error, at: read.errorUpdatedAt });

  // The time tells one read's failure from another's, e.g. once the member
  // opens the next conversation.
  const kept = read.isPending && read.errorUpdatedAt === last.at ? last.error : null;
  const error = read.error ?? kept;
  const { refetch } = read;
  const retry = useCallback(() => void refetch(), [refetch]);
  return {
    error,
    // fetchStatus is read only beside an error: TanStack Query renders a
    // page again as each field it reads changes, so every page without one
    // would render at each poll, e.g. the Outbox's.
    retrying: error !== null && read.fetchStatus !== "idle",
    retry,
  };
}
