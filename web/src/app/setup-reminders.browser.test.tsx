import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { appRouter } from "@/test/app-router";
import { boxOf } from "@/test/layout";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import { memberSession } from "@/test/server";
import { phoneSize } from "@/test/viewport";

describe("the setup reminders in the app", () => {
  it("stack under a phone's top bar, above the page, within its width", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    const api = mailApi([conversation(1)], [listedAccount(1, "ana@example.com")]);
    api.server.session = { ...memberSession, emailVerified: false };
    const router = await appRouter("/mail/inbox", api.server);
    await render(<RouterProvider router={router} />);

    const reminders = page.getByRole("region", { name: "Setup reminders" });
    await expect.element(reminders.getByText(/Your email address isn't verified/)).toBeVisible();
    await expect
      .element(reminders.getByRole("link", { name: "Verify it in Security" }))
      .toBeVisible();
    // On a phone the place's heading sits in the top bar, the page's own bar.
    const heading = page.getByRole("heading", { level: 1, name: "Inbox" });
    await expect.element(heading).toBeVisible();
    const topBar = heading.element().closest("header");
    expect(topBar).not.toBeNull();

    await expect.element(reminders).toBeBelow(page.getByRole("banner"));
    await expect.element(page.getByRole("grid")).toBeBelow(reminders);
    // The banner wraps within the window rather than widening the page.
    await expect.poll(() => boxOf(reminders).right).toBeLessThanOrEqual(innerWidth);
    await expect.element(document.documentElement).not.toScrollSideways();
  });
});
