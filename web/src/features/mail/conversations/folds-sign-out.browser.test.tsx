import { testQueryClient } from "@/test/query-client";
import { expect, it } from "vite-plus/test";
import { renderHook } from "vitest-browser-react";
import { clearAccountData } from "@/api/account-data";
import { accountFold, setUnfolded, useUnfolded } from "./folds";

// This file loads the folds module once, as a page does: in a file with
// other loads, an earlier load's clearing would clear the folds too.

const tabKey = "amplop-sidebar-folds";
const lastKey = "amplop-sidebar-last-folds";

it("ends the folds with the member's session, in this tab and for new ones", async () => {
  const { result } = await renderHook(() => useUnfolded());
  setUnfolded(accountFold(7), true);
  await expect.poll(() => [...result.current]).toEqual(["account:7"]);

  clearAccountData(testQueryClient());

  await expect.poll(() => result.current.size).toBe(0);
  expect(sessionStorage.getItem(tabKey)).toBeNull();
  expect(localStorage.getItem(lastKey)).toBeNull();
});
