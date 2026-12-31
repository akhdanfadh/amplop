import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { CurrentSession } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import { adminSession, data, memberSession, restoredMaintenance } from "@/test/server";

// What a member whom maintenance keeps out reads there is in
// maintenance.browser.test.tsx.

/**
 * open renders the app at address, over a server with mail, for session.
 */
async function open(address: string, session: CurrentSession): Promise<void> {
  const { server } = mailApi([conversation(1)], [listedAccount(1, "ana@example.com")]);
  server.session = session;
  server.on("GET", "/api/v0/members", () => data({ members: [] }));
  server.on("GET", "/api/v0/maintenance/settings", () => data(restoredMaintenance));
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
}

/**
 * under returns an administrator's session during maintenance for reason.
 */
const under = (reason: "by-hand" | "restore"): CurrentSession => ({
  ...adminSession,
  underMaintenance: true,
  maintenanceReason: reason,
});

const afterRestore = {
  reason: "restore",
  sentence:
    "amplop is under maintenance after a restore: only administrators can sign in, until one of them ends it.",
  link: "See what to check",
  leadsTo: "Restored from a backup",
} as const;
const byHand = {
  reason: "by-hand",
  sentence:
    "amplop is under maintenance: only administrators can use it, until one of them ends maintenance.",
  link: "Open Maintenance",
  leadsTo: "Maintenance",
} as const;

const banner = () => page.getByRole("region", { name: "Maintenance", exact: true });

describe("the maintenance banner", () => {
  it.each([
    { address: "/mail/inbox", ...afterRestore },
    { address: "/settings/members", ...afterRestore },
    { address: "/mail/inbox", ...byHand },
  ])("tells an administrator on $address who gets in and how it ends ($reason)", async (row) => {
    // When
    await open(row.address, under(row.reason));

    // Then
    await expect.element(banner()).toHaveTextContent(`${row.sentence} ${row.link}.`);
  });

  // DESIGN.md "Feedback": on the page it leads to, a banner keeps its sentence
  // and drops its link.
  it.each([afterRestore, byHand])(
    "leads to the page that ends it, and there drops its link ($reason)",
    async (row) => {
      // Given
      await open("/mail/inbox", under(row.reason));

      // When
      await userEvent.click(banner().getByRole("link", { name: row.link }));

      // Then
      await expect
        .element(page.getByRole("heading", { level: 1, name: row.leadsTo, exact: true }))
        .toBeVisible();
      await expect.element(banner().getByRole("link")).not.toBeInTheDocument();
      await expect.element(banner()).toHaveTextContent(row.sentence);
    },
  );

  // The page has the same link itself.
  it("has no link on Maintenance after a restore", async () => {
    // When
    await open("/settings/maintenance", under("restore"));

    // Then
    await expect.element(banner()).toHaveTextContent(afterRestore.sentence);
    expect(banner().getByRole("link").query()).toBeNull();
  });

  it("says nothing without maintenance", async () => {
    // When
    await open("/mail/inbox", memberSession);

    // Then
    await expect.element(page.getByText("Subject 1")).toBeVisible();
    expect(banner().query()).toBeNull();
  });
});
