import { useSyncExternalStore } from "react";
import { onlineManager } from "@tanstack/react-query";

/**
 * useOnline says whether the browser reports a connection, as TanStack
 * Query reads it. Whether a read waits for it is its failure's retrying
 * (useReadFailure): some reads run offline too.
 */
export function useOnline(): boolean {
  return useSyncExternalStore(
    (onChange) => onlineManager.subscribe(onChange),
    () => onlineManager.isOnline(),
    () => true,
  );
}
