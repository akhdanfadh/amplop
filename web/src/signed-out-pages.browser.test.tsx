import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { showError } from "@/components/ui/toast";
import { appRouter } from "@/test/app-router";

// What every signed-out page does (SignedOutPage), shown on one of them.
// Each page's own flows sit with its feature, e.g. the "password reset
// pages" tests.

describe("signed-out pages", () => {
  it("open with focus on their title", async () => {
    const router = await appRouter("/forgot-password");
    await render(<RouterProvider router={router} />);

    await expect.element(page.getByRole("heading", { name: "Reset your password" })).toHaveFocus();
  });

  // The logo above the card stays from page to page, and keeps focus by itself.
  it("take focus from the logo that opened them", async () => {
    // Given
    const router = await appRouter("/forgot-password");
    await render(<RouterProvider router={router} />);
    await expect.element(page.getByRole("heading", { level: 1 })).toHaveFocus();

    // When
    await userEvent.click(page.getByRole("link", { name: "amplop" }));

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toHaveFocus();
  });

  it("leave focus on a toast the member is in", async () => {
    // Given
    const router = await appRouter("/sign-in");
    await render(<RouterProvider router={router} />);
    await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();
    showError("Couldn't archive");
    const close = page.getByRole("button", { name: "Close" });
    await expect.element(close).toBeVisible();
    close.element().focus();

    // When
    await router.navigate({ to: "/forgot-password" });

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Reset your password" }))
      .toBeInTheDocument();
    await expect.element(close).toHaveFocus();
  });
});
