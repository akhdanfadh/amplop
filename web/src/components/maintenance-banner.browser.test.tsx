import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { CurrentSession } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import { adminSession, data, memberSession } from "@/test/server";

/**
 * open renders the app at address, over a server with mail, for session during
 * maintenance.
 */
async function open(address: string, session: CurrentSession): Promise<void> {
  const { server } = mailApi([conversation(1)], [listedAccount(1, "ana@example.com")]);
  server.session = { ...session, underMaintenance: true };
  server.on("GET", "/api/v0/members", () => data({ members: [] }));
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
}

const sentence =
  "amplop is under maintenance after a restore: only administrators can sign in, until one of them ends it.";
const banner = () => page.getByRole("region", { name: "Maintenance", exact: true });
const link = () => banner().getByRole("link", { name: "See what to check" });

describe("the maintenance banner", () => {
  it.each(["/mail/inbox", "/settings/members"])(
    "tells an administrator on %s who can sign in and how it ends",
    async (address) => {
      // When
      await open(address, adminSession);

      // Then
      await expect.element(banner()).toHaveTextContent(`${sentence} See what to check.`);
    },
  );

  // DESIGN.md "Feedback": on the page it leads to, a banner keeps its sentence
  // and drops its link.
  it("leads to the page that ends it, and there drops its link", async () => {
    // Given
    await open("/mail/inbox", adminSession);

    // When
    await userEvent.click(link());

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Restored from a backup" }))
      .toBeVisible();
    await expect.element(link()).not.toBeInTheDocument();
    await expect.element(banner()).toHaveTextContent(sentence);
  });

  it("says nothing to a member", async () => {
    // When
    await open("/mail/inbox", memberSession);

    // Then
    await expect.element(page.getByText("Subject 1")).toBeVisible();
    expect(banner().query()).toBeNull();
  });
});
