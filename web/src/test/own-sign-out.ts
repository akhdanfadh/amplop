import { page } from "vite-plus/test/browser/context";

/**
 * ownSignOut returns Security's Sign out of this browser: in its row, or below
 * the list where no row names this browser.
 */
export const ownSignOut = () => {
  const row = page.getByRole("listitem").filter({ hasText: "This browser" });
  return row
    .getByRole("button", { name: "Sign out", exact: true })
    .or(row.getByRole("button", { name: "Signing out...", exact: true }))
    .or(page.getByRole("button", { name: "Sign out of this browser" }));
};
