import { useQueryClient } from "@tanstack/react-query";
import { getGetTOTPStatusQueryKey } from "@/api/generated/amplop";
import type { TotpStatus } from "@/api/generated/model";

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
