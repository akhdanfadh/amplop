import { testQueryClient } from "@/test/query-client";
import { expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { showError, Toaster } from "@/components/ui/toast";
import { clearAccountCache } from "./session-cache";

it("closes every toast, so the next member sees none of the last one's", async () => {
  await render(<Toaster />);
  showError("Couldn't sign out");
  await expect.element(page.getByRole("alertdialog")).toBeVisible();

  clearAccountCache(testQueryClient());
  await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
});

it("keeps the browser's own values: its theme and whether the sidebar is open", () => {
  localStorage.setItem("amplop-theme", "dark");
  localStorage.setItem("amplop-sidebar-open", "false");

  clearAccountCache(testQueryClient());

  expect(localStorage.getItem("amplop-theme")).toBe("dark");
  expect(localStorage.getItem("amplop-sidebar-open")).toBe("false");
});

// A page beside the app on its origin, e.g. the public site's landing
// page, keeps keys of its own.
it("leaves what other pages on the origin kept", () => {
  localStorage.setItem("site-banner-closed", "true");

  clearAccountCache(testQueryClient());

  expect(localStorage.getItem("site-banner-closed")).toBe("true");
});
