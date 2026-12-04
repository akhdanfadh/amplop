import { testQueryClient } from "@/test/query-client";
import { expect, it } from "vite-plus/test";
import { clearAccountData } from "./account-data";

it("keeps the browser's own values: its theme and whether the sidebar is open", () => {
  localStorage.setItem("amplop-theme", "dark");
  localStorage.setItem("amplop-sidebar-open", "false");

  clearAccountData(testQueryClient());

  expect(localStorage.getItem("amplop-theme")).toBe("dark");
  expect(localStorage.getItem("amplop-sidebar-open")).toBe("false");
});

// A value is the member's unless the browser's list names it, so one its
// author never registered still ends with the session.
it("ends every other value amplop kept, in both storages", () => {
  localStorage.setItem("amplop-new-preference", "1");
  sessionStorage.setItem("amplop-new-draft", "Dear Ana");

  clearAccountData(testQueryClient());

  expect(localStorage.getItem("amplop-new-preference")).toBeNull();
  expect(sessionStorage.getItem("amplop-new-draft")).toBeNull();
});

// A page beside the app on its origin, e.g. the public site's landing
// page, keeps keys of its own.
it("leaves what other pages on the origin kept", () => {
  localStorage.setItem("site-banner-closed", "true");

  clearAccountData(testQueryClient());

  expect(localStorage.getItem("site-banner-closed")).toBe("true");
});
