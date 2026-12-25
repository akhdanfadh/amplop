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
