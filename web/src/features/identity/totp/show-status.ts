import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { cachedRead } from "@/api/cached-read";
import {
  getGetTOTPStatusQueryKey,
  getGetTOTPStatusQueryOptions,
  useStopTOTPOffer,
} from "@/api/generated/amplop";
import type { ResponseTotpStatus, TotpStatus } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";

/**
 * readStatusOnce reads the status for a guard or a loader whose page opens
 * without it too: cachedRead, sent once, unless it joins a read already
 * running, since the waits between retries would hold the page. Sent also when
 * the browser reports offline, so it does not wait for the connection. It
 * throws the read's failure.
 */
export function readStatusOnce(client: QueryClient): Promise<ResponseTotpStatus> {
  return cachedRead(client, {
    ...getGetTOTPStatusQueryOptions(),
    networkMode: "always",
    retry: false,
  });
}

/**
 * useShowStatus returns a function that puts a write's known result in the
 * cache, so the page moves on at once instead of after a read. A read sent
 * before the write may still be on its way with the status from before it, so
 * it is canceled first. That puts back what the cache held before the read, and
 * is done once the promise resolves (TanStack Query, cancelQueries).
 */
export function useShowStatus(): (next: TotpStatus) => Promise<void> {
  const client = useQueryClient();
  return async (next) => {
    await client.cancelQueries({ queryKey: getGetTOTPStatusQueryKey() });
    client.setQueryData(getGetTOTPStatusQueryKey(), { data: next });
  };
}

/**
 * useStopOffer returns the write that has amplop offer two-factor
 * authentication no more, and then the cached status say so.
 *
 * DESIGN: only that field: the rest of the answer is as old as the press, and a
 * setup may have begun since. The status keeps its time, too, since the setup
 * tells by it whether a read came after a lost cancel (useSetupFlow's
 * lostCancel).
 */
export function useStopOffer(): ReturnType<typeof useStopTOTPOffer<ApiError>> {
  const client = useQueryClient();
  return useStopTOTPOffer({
    mutation: {
      onSuccess: () => {
        const queryKey = getGetTOTPStatusQueryKey();
        client.setQueryData(
          queryKey,
          (held) => held && { ...held, data: { ...held.data, offered: false } },
          { updatedAt: client.getQueryState(queryKey)?.dataUpdatedAt },
        );
      },
    },
  });
}
