import { expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { openFirst } from "@/test/first-page";
import { pressTextAbove } from "@/test/press-text";

// A file of its own: its test starts before any press (openFirst).

it("goes on from plain text pressed on the first page", async () => {
  // Given
  await openFirst("/settings/security");
  await expect.element(page.getByRole("region", { name: "Settings page" })).toHaveFocus();
  const link = page.getByRole("link", { name: "reset your password" });
  await expect.element(link).toBeVisible();

  // When: the words before the link.
  await pressTextAbove(link.element());

  // Then
  await userEvent.keyboard("{Tab}");
  await expect.element(link).toHaveFocus();
});
