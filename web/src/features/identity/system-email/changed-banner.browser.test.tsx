import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { RouterProvider } from "@tanstack/react-router";
import { getGetCurrentSessionQueryKey, getGetSystemEmailQueryKey } from "@/api/generated/amplop";
import type { CurrentSession, SystemEmailSettings } from "@/api/generated/model";
import { dayAndTime, dayDate } from "@/lib/datetime";
import { appRouter } from "@/test/app-router";
import { testQueryClient } from "@/test/query-client";
import {
  adminSession,
  data,
  fakeServer,
  memberSession,
  testedSystemEmail,
  type Server,
} from "@/test/server";
import { stubRouter } from "@/test/stub-router";
import { twoFrames } from "@/test/wait";
import { SystemEmailChanged } from "./changed-banner";

const until = "2026-11-19T09:38:00Z";
const changed: SystemEmailSettings = {
  ...testedSystemEmail,
  savedByEmail: "sam@example.com",
  changeShownUntil: until,
};
const savedAt = dayAndTime.format(new Date(changed.savedAt));
const lastDay = dayDate.format(new Date(until));

/**
 * answers has server answer the system email read with settings from now on,
 * nothing saved when left out.
 */
function answers(server: Server, settings?: SystemEmailSettings): void {
  server.on("GET", "/api/v0/system-email", () => data({ settings }));
}

/**
 * open shows SystemEmailChanged alone at address for session, which the query
 * client already holds, as the route guard leaves it, on a server whose
 * settings are settings. It returns the query client and the server.
 */
async function open(
  settings: SystemEmailSettings,
  { session = adminSession, address = "/" }: { session?: CurrentSession; address?: string } = {},
) {
  const server = fakeServer(session).install();
  answers(server, settings);
  const client = testQueryClient();
  client.setQueryData(getGetCurrentSessionQueryKey(), { data: session });
  await stubRouter(null, {
    at: address,
    pages: ["/", "/settings/system-email"],
    layout: (shown) => (
      <>
        <SystemEmailChanged />
        {shown}
      </>
    ),
    client,
  });
  await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();
  return { client, server };
}

/**
 * banner returns the banner in its status, whose changes a screen reader
 * announces.
 */
const banner = () => page.getByRole("status").getByRole("region", { name: "System email changed" });

describe("SystemEmailChanged", () => {
  // DESIGN.md "Feedback", "Banners": whoever is in the account could dismiss it.
  it("tells an administrator when and from whose account, with no control to dismiss it", async () => {
    // When
    await open(changed);

    // Then
    await expect
      .element(banner())
      .toHaveTextContent(
        `System email was changed on ${savedAt} from sam@example.com's member account. If you didn't expect this, check the settings. Shown until ${lastDay}.`,
      );
    await expect
      .element(banner().getByRole("link", { name: "check the settings" }))
      .toHaveAttribute("href", "/settings/system-email");
    expect(banner().getByRole("link").elements()).toHaveLength(1);
    expect(banner().getByRole("button").elements()).toHaveLength(0);
  });

  it("says your account to the administrator whose account made the change", async () => {
    // When
    await open({ ...changed, savedByEmail: adminSession.email });

    // Then
    await expect
      .element(banner())
      .toHaveTextContent(
        `System email was changed on ${savedAt} from your account. If this wasn't you, check the settings. Shown until ${lastDay}.`,
      );
  });

  it("shows a member nothing, and reads no settings for them", async () => {
    // When
    const { server } = await open(changed, { session: memberSession });

    // Then
    await twoFrames();
    expect(banner().query()).toBeNull();
    expect(server.requests.map(({ path }) => path)).not.toContain("/api/v0/system-email");
  });

  it("shows a member nothing of an administrator's answer the browser still holds", async () => {
    // Given
    const { client } = await open(changed, { session: memberSession });

    // When
    client.setQueryData(getGetSystemEmailQueryKey(), { data: { settings: changed } });

    // Then
    await twoFrames();
    expect(banner().query()).toBeNull();
  });

  it("keeps its words but not its link on System email", async () => {
    // When
    await open(changed, { address: "/settings/system-email" });

    // Then
    await expect
      .element(banner().getByText(/If you didn't expect this, check the settings\. Shown until/))
      .toBeVisible();
    expect(banner().getByRole("link").query()).toBeNull();
  });

  it.each([
    { now: "its time is over", settings: testedSystemEmail },
    { now: "the settings are removed", settings: undefined },
  ])("leaves at the next read once $now", async ({ settings }) => {
    // Given
    const { client, server } = await open(changed);
    await expect.element(banner()).toBeVisible();
    answers(server, settings);

    // When
    await client.invalidateQueries({ queryKey: getGetSystemEmailQueryKey() });

    // Then
    await expect.element(banner()).not.toBeInTheDocument();
  });

  // DESIGN.md "Feedback", "Banners", gives the order.
  it("stands under the conditions of the moment and above the setup reminders", async () => {
    // Given an administrator who still owes a setup step, while syncing has
    // stopped, the lowest condition of the moment.
    const server = fakeServer({ ...adminSession, emailVerified: false });
    answers(server, changed);
    server.on("GET", "/api/v0/connected-accounts", () => data({ accounts: [], syncStopped: true }));
    server.on("GET", "/api/v0/totp", () =>
      data({ status: "on", backupCodesLeft: 10, backupCodesWaiting: false, offered: false }),
    );
    server.on("GET", "/api/v0/sessions", () =>
      data({ sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
    );

    // When
    await render(<RouterProvider router={await appRouter("/settings/security", server)} />);

    // Then
    await expect
      .element(banner())
      .toBeBelow(page.getByRole("region", { name: "Mail sync stopped" }));
    await expect.element(page.getByRole("region", { name: "Setup reminders" })).toBeBelow(banner());
  });
});
