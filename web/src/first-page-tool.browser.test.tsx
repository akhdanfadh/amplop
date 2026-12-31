import { expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { openFirst, pressAsTool } from "@/test/first-page";

// A file of its own: its test starts before any press (openFirst).

it("lets the first Tab go on where a tool opened the page from a menu", async () => {
  // Given
  await openFirst("/mail/inbox");
  await expect.element(page.getByRole("region", { name: "Mail page" })).toHaveFocus();
  await pressAsTool(page.getByRole("button", { name: "ana@example.com" }));
  await pressAsTool(page.getByRole("link", { name: "Settings" }));
  await expect.element(page.getByRole("region", { name: "Settings page" })).toHaveFocus();
  const first = page.getByRole("link", { name: "Turn on two-factor authentication" });
  await expect.element(first).toBeVisible();

  // When
  await userEvent.keyboard("{Tab}");

  // Then
  await expect.element(first).toHaveFocus();
});
