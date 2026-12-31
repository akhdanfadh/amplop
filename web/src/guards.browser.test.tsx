import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { CurrentSession, ListedMembers, RegistrationSettings } from "@/api/generated/model";
import { sessionFreshMs } from "@/api/session";
import { appRouter } from "@/test/app-router";
import { adminSession, data, fakeServer, lose, memberSession } from "@/test/server";

// The tests of the route table's guards (web/README.md "Routes"), through
// the app's own routes.

const members: ListedMembers = {
  members: [
    {
      allowedActions: [],
      deactivatedAt: null,
      email: "ana@example.com",
      emailVerified: true,
      id: 1,
      joinedAt: "2026-01-01T00:00:00Z",
      role: "admin",
      totpEnabled: true,
    },
  ],
};

const registration: RegistrationSettings = {
  allowedActions: ["open", "close"],
  status: "closed",
  systemEmailTested: true,
};

/**
 * adminServer returns a server for session that answers what the
 * administrator's pages read, with nothing to report.
 */
function adminServer(session: CurrentSession) {
  const server = fakeServer(session);
  server.on("GET", "/api/v0/members", () => data(members));
  server.on("GET", "/api/v0/registration/settings", () => data(registration));
  return server;
}

describe("the signed-in guard", () => {
  it("opens sign-in, and never the app, once a signed-out page has found the session ended", async () => {
    // Given /verify-email, which read a member's session whose cookie another
    // tab has signed out since, and then reads that it ended. The member's
    // address is not verified, so where the page's link leads tells of the read.
    const router = await appRouter("/verify-email", fakeServer(), (client) =>
      client.setQueryData(
        getGetCurrentSessionQueryKey(),
        { data: { ...memberSession, emailVerified: false } },
        { updatedAt: Date.now() - sessionFreshMs - 1 },
      ),
    );
    await render(<RouterProvider router={router} />);
    await expect
      .element(page.getByRole("link", { name: "Ask for a new link" }))
      .toHaveAttribute("href", expect.stringContaining("/sign-in"));
    const opened: string[] = [];
    router.subscribe("onResolved", ({ toLocation }) => opened.push(toLocation.pathname));

    // When the member presses the logo, the way into the app from there.
    await userEvent.click(page.getByRole("link", { name: "amplop" }));

    // Then sign-in opens at once.
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    expect(opened).toEqual(["/sign-in"]);
  });

  it("says again that the page couldn't load, and never opens sign-in, while amplop can't be reached", async () => {
    // Given a member's first page, which failed since no answer came.
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/sessions/current", () => lose());
    const reads = () =>
      server.requests.filter((asked) => asked.url.pathname === "/api/v0/sessions/current").length;
    const router = await appRouter("/settings/security", server);
    await render(<RouterProvider router={router} />);
    const failed = page.getByRole("heading", { name: "Couldn't load this page" });
    await expect.element(failed).toBeVisible();
    const before = reads();

    // When Try again gets no answer either.
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.poll(reads).toBeGreaterThan(before);
    await expect.poll(() => router.state.status).toBe("idle");

    // Then the page says the same, at its own address: nobody said that the
    // member is signed out.
    await expect.element(failed).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });
});

describe("sign-in's guard", () => {
  it("sends a signed-in member who opens its address to their mail", async () => {
    // When
    const router = await appRouter("/sign-in", fakeServer(memberSession));

    // Then
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  it("opens the form for a pressed way to sign in before amplop says who is signed in", async () => {
    // Given
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));

    // When
    await render(<RouterProvider router={await appRouter("/sign-in?prompt=login", server)} />);

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
  });
});

describe("the two-factor pages' guards", () => {
  it("sends a visitor without a session from the offer to sign-in, which keeps where it leads", async () => {
    // When
    const router = await appRouter("/two-factor-setup?redirect=%2Fsettings%2Fsecurity");

    // Then
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/settings/security" });
  });

  it("opens the mail for an account that is offered nothing, when the offer leads nowhere else", async () => {
    // Given
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/totp", () =>
      data({ status: "on", backupCodesLeft: 10, backupCodesWaiting: false, offered: false }),
    );

    // When
    const router = await appRouter("/two-factor-setup", server);

    // Then
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  it.each([
    { address: "/two-factor-setup", title: /^Turn on two.factor/ },
    { address: "/settings/security", title: "Security" },
  ] as const)(
    "opens $address, which reads two-factor first, also offline once the session was read",
    async ({ address, title }) => {
      // Given a session read before the connection went: without one, the guard
      // waits for the connection (readSession).
      const server = fakeServer(memberSession);
      server.on("GET", "/api/v0/totp", () =>
        data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false, offered: true }),
      );
      server.on("GET", "/api/v0/sessions", () =>
        data({ sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
      );
      const router = await appRouter("/forgot-password", server, (client) =>
        client.setQueryData(getGetCurrentSessionQueryKey(), { data: memberSession }),
      );
      await render(<RouterProvider router={router} />);
      onlineManager.setOnline(false);
      onTestFinished(() => onlineManager.setOnline(true));

      // When
      void router.navigate({ to: address });

      // Then
      await expect.element(page.getByRole("heading", { level: 1, name: title })).toBeVisible();
    },
  );

  it("opens the two-factor page under Security", async () => {
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/totp", () =>
      data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false, offered: true }),
    );
    const router = await appRouter("/settings/security/two-factor", server);
    expect(router.state.location.pathname).toBe("/settings/security/two-factor");
    expect(router.state.matches.every((match) => match.status === "success")).toBe(true);
  });
});

describe("the administrator guard", () => {
  const pages = [
    ["/settings/members", "Members"],
    ["/settings/registration", "Registration"],
    ["/settings/maintenance", "Maintenance"],
    ["/settings/system-email", "System email"],
  ];

  it.each(pages)("shows a member Page not found at %s", async (address, title) => {
    const server = adminServer(memberSession);
    const router = await appRouter(address, server);
    await render(<RouterProvider router={router} />);

    await expect
      .element(page.getByRole("heading", { level: 1, name: "Page not found" }))
      .toBeVisible();
    expect(router.state.location.pathname).toBe(address);
    expect(page.getByRole("heading", { level: 1, name: title, exact: true }).query()).toBeNull();
    // The guard refuses before the page's loader reads anything.
    const read = server.requests.map((asked) => asked.url.pathname);
    expect(read).not.toContain("/api/v0/members");
    expect(read).not.toContain("/api/v0/registration/settings");
    expect(read).not.toContain("/api/v0/system-email");
  });

  it.each(pages)("opens %s for an administrator", async (address, title) => {
    const router = await appRouter(address, adminServer(adminSession));
    await render(<RouterProvider router={router} />);

    await expect
      .element(page.getByRole("heading", { level: 1, name: title, exact: true }))
      .toBeVisible();
    expect(router.state.location.pathname).toBe(address);
  });
});
