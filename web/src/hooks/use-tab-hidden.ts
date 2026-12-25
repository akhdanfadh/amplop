import { useSyncExternalStore } from "react";

/**
 * useTabHidden reports whether the page's tab is hidden.
 */
export function useTabHidden(): boolean {
  return useSyncExternalStore(
    (changed) => {
      document.addEventListener("visibilitychange", changed);
      return () => document.removeEventListener("visibilitychange", changed);
    },
    () => document.visibilityState === "hidden",
  );
}
