import { expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { openFirst } from "@/test/first-page";

// A file of its own: its test starts before any press (openFirst).

it("starts at the home of the page Back opens, where no control had focus", async () => {
  // Given: as after a reload, with a page to go back to.
  const { router } = await openFirst("/settings/connected-accounts");
  await router.navigate({ to: "/settings/security" });
  await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
  await expect.element(page.getByRole("region", { name: "Settings page" })).toHaveFocus();
  await userEvent.keyboard("{ArrowDown}");

  // When
  router.history.back();

  // Then
  const title = page.getByRole("heading", { level: 1, name: "Connected accounts" });
  await expect.element(title).toHaveFocus();
});
