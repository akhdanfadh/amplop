import { testQueryClient } from "@/test/query-client";
import { expect, it } from "vite-plus/test";
import { renderHook } from "vitest-browser-react";
import { clearAccountData } from "@/api/account-data";
import { requestRowFocus, useAskedRow } from "./focus-request";

it("ends an open request with the member's session", async () => {
  // Given
  const { result } = await renderHook(() =>
    useAskedRow({ key: "inbox ", loaded: true, rowFor: ({ id }) => id }),
  );
  requestRowFocus("inbox ", { id: "b", dateMs: 2, stays: false });
  await expect.poll(() => result.current.askedRow).toBe("b");

  // When
  clearAccountData(testQueryClient());

  // Then
  await expect.poll(() => result.current.askedRow).toBeUndefined();
});

/**
 * useStarredList is the row Starred's list is asked to focus.
 */
function useStarredList() {
  return useAskedRow({ key: "starred ", loaded: true, rowFor: ({ id }) => id });
}

it("ends an open request as its list goes, e.g. one hidden on a phone", async () => {
  // Given
  const { result, unmount } = await renderHook(useStarredList);
  requestRowFocus("starred ", { id: "b", dateMs: 2, stays: false });
  await expect.poll(() => result.current.askedRow).toBe("b");

  // When
  await unmount();
  const later = await renderHook(useStarredList);

  // Then
  expect(later.result.current.askedRow).toBeUndefined();
});
