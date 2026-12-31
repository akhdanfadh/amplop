import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { browserAppRouter } from "@/test/app-router";
import { data, held } from "@/test/server";
import { tell } from "@/test/tell";
import { twoFrames } from "@/test/wait";
import { off, onNotice, toCodes, toQr } from "./test/helpers";

// The question about leaving a setup, on the browser's own history, where Back
// moves the address before the router asks: a history in memory asks nothing on
// Back.

/**
 * askWhileFinishing opens the two-factor page from Security, saves a setup's
 * codes, and asks the page's question with Back. It returns the router, and
 * finish, which has amplop answer that two-factor is on.
 */
async function askWhileFinishing() {
  const api = off();
  api.server.on("GET", "/api/v0/connected-accounts/providers", () => data({ offered: [] }));
  const answer = held();
  // Also for a test that never finishes: transport holds every other request
  // until a finish settles, the next test's too.
  onTestFinished(answer.resolve);
  api.server.once("POST", "/api/v0/totp/enrollment/finish", async (_, earlier) => {
    await answer.promise;
    return earlier();
  });
  const router = await browserAppRouter("/settings/security", api.server);
  await render(<RouterProvider router={router} />);
  await router.navigate({ to: "/settings/security/two-factor" });
  await toQr();
  await toCodes();
  await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
  history.back();
  await expect.element(page.getByRole("alertdialog")).toBeVisible();
  return { router, finish: answer.resolve };
}

describe("the two-factor page with its question opened by Back", () => {
  it("leaves the next Back working once the setup has finished", async () => {
    // Given
    const { router, finish } = await askWhileFinishing();
    finish();
    await expect.element(page.getByText(onNotice)).toBeVisible();
    await router.navigate({ to: "/settings/connected-accounts" });
    const accounts = page.getByRole("heading", { level: 1, name: "Connected accounts" });
    await expect.element(accounts).toBeVisible();

    // When
    history.back();

    // Then
    const security = page.getByRole("heading", { level: 1, name: "Security" });
    await expect.element(security).toBeVisible();
    expect(location.pathname).toBe("/settings/security");
  });

  // A step in the history would stop the start page, a new document, from
  // loading.
  it("takes no step in the history as a sign-out in another tab opens the start page", async () => {
    // Given
    const { router } = await askWhileFinishing();
    const step = vi.spyOn(history, "go");
    onTestFinished(() => step.mockRestore());
    let opened = 0;
    router.options.context.openStartPage = () => void (opened += 1);

    // When
    await tell("signed-out");

    // Then
    await expect.poll(() => opened).toBe(1);
    await twoFrames();
    expect(step).not.toHaveBeenCalled();
  });
});
