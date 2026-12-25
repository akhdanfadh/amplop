import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetTOTPStatusQueryKey } from "@/api/generated/amplop";
import type {
  ConversationRow,
  CurrentSession,
  ListedMembers,
  ListedSessions,
  RegistrationSettings,
  TotpStatus,
} from "@/api/generated/model";
import { refreshNewest } from "@/features/mail/conversations/mail-data";
import { appRouter } from "@/test/app-router";
import { unreadMs } from "@/components/ui/alert-dialog";
import { fakeClock } from "@/test/clock";
import { conversation, listedAccount, mailApi, message, type MailApi } from "@/test/mail-api";
import { adminSession, data, fakeServer, memberSession } from "@/test/server";

// The tests of the one rule for a session that ends on an open page
// (watchSessionEnd, web/README.md "Routes"), through the app's own pages.

let api: MailApi;

const twoFactorOff: TotpStatus = { status: "off", backupCodesLeft: 0, backupCodesWaiting: false };

/**
 * The session of an administrator who must set up two-factor
 * authentication first, which opens only the setup card.
 */
const setupSession: CurrentSession = { ...adminSession, totpRequired: true };

/**
 * The signed-in browsers, this one alone.
 */
const browsers: ListedSessions = {
  maxSessions: 100,
  sessions: [
    {
      id: "0193c8a0-0000-7000-8000-000000000001",
      browser: "Firefox",
      os: "Linux",
      signedInAt: "2026-11-01T10:00:00Z",
      signedInFrom: "203.0.113.7",
      lastActiveAt: "2026-11-01T10:00:00Z",
      current: true,
    },
  ],
};

/**
 * The members of this amplop, one beside the administrator who looks.
 */
const members: ListedMembers = {
  members: [
    {
      id: 2,
      email: "bo@example.com",
      role: "member",
      joinedAt: "2026-03-01T09:00:00Z",
      emailVerified: true,
      totpEnabled: false,
      deactivatedAt: null,
      allowedActions: ["deactivate", "reactivate"],
    },
  ],
};

const registration: RegistrationSettings = {
  status: "closed",
  systemEmailTested: true,
  allowedActions: ["open", "close"],
};

/**
 * open renders the app at address, width wide, for the member of session,
 * over row and one account, with row's message and its content, and returns
 * its router. The settings pages' reads are answered too.
 */
async function open(
  address: string,
  row: ConversationRow,
  { width = 1440, session = memberSession } = {},
) {
  await page.viewport(width, 900);
  api = mailApi([row], [listedAccount(1, "ana@example.com")]);
  api.server.session = session;
  api.server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  api.server.on("GET", "/api/v0/sessions", () => data(browsers));
  api.server.on("GET", "/api/v0/members", () => data(members));
  api.server.on("GET", "/api/v0/registration/settings", () => data(registration));
  // The one message of row, from Bo, for the reply to answer.
  api.messages[row.id] = [message(row)];
  const router = await appRouter(address, api.server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * endSession ends the session on the server, and has the page find out
 * from its next read, as the mail list's refresh does.
 */
async function endSession(router: Awaited<ReturnType<typeof appRouter>>): Promise<void> {
  api.signedOut = true;
  await refreshNewest(router.options.context.queryClient);
}

/**
 * openWithUnsent renders the app as open does, with an unsent message in the
 * compose window, which keeps every page open once the session ends, and
 * returns its router.
 */
async function openWithUnsent(options?: Parameters<typeof open>[2]) {
  const router = await open("/compose", conversation(1), options);
  await userEvent.type(unsent(), "Lunch");
  return router;
}

/**
 * unsent returns the subject of the message in the compose window.
 */
const unsent = () => page.getByRole("textbox", { name: "Subject" });

/**
 * banner returns the banner that says the session ended. It is in a live
 * region, so a screen reader announces it (DESIGN.md "Banners").
 */
const banner = () => page.getByRole("status").getByRole("region", { name: "Signed out" });

describe("an ended session", () => {
  it("opens sign-in, which says why and returns here, with nothing to lose", async () => {
    const row = conversation(1);
    const router = await open("/mail/inbox", row);
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();

    await endSession(router);

    await expect.element(page.getByText("Your session ended. Sign in to continue.")).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/mail/inbox" });
  });

  it("keeps a typed reply to copy, then opens sign-in once it is discarded", async () => {
    const clock = fakeClock();
    const row = conversation(1);
    const router = await open(`/mail/inbox/${row.id}`, row);
    await userEvent.click(page.getByRole("button", { name: "Reply", exact: true }).last());
    const typed = page.getByRole("textbox", { name: "Message" });
    await userEvent.type(typed, "See you at nine.");

    await endSession(router);

    await expect.element(banner()).toBeVisible();
    await expect.element(typed).toHaveValue("See you at nine.");
    expect(router.state.location.pathname).toBe(`/mail/inbox/${row.id}`);
    // The list's refresh failed on the same 401: amplop answered, so the
    // list doesn't say it isn't answering. It would say so as it draws the
    // failed refresh, which a second of the clock is well past.
    await clock.advance(1000);
    expect(page.getByText("Couldn't refresh.").query()).toBeNull();

    // A press says why it failed, at the button, as any failure does.
    const reply = page.getByRole("form", { name: "Reply" });
    await userEvent.click(reply.getByRole("button", { name: "Send" }));
    await expect.element(reply.getByRole("alert")).toHaveTextContent("It failed.");
    await expect.element(typed).toHaveValue("See you at nine.");

    await userEvent.click(page.getByRole("button", { name: "Discard" }));
    const discard = page.getByRole("alertdialog").getByRole("button", { name: "Discard" });
    await expect.element(discard).toBeVisible();
    // The dialog takes no press before, counted from the frame that draws it,
    // which advance(0) waits for.
    await clock.advance(0);
    await clock.advance(unreadMs);
    await userEvent.click(discard);

    await expect.element(page.getByText("Your session ended. Sign in to continue.")).toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: `/mail/inbox/${row.id}` });
  });

  it("keeps the compose window's message on a phone, saying so in the window", async () => {
    const row = conversation(1);
    const router = await open("/compose", row, { width: 390 });
    const window = page.getByRole("dialog");
    await userEvent.type(window.getByRole("textbox", { name: "Subject" }), "Lunch");

    await endSession(router);

    // In the window, which covers the frame's place for it; only one shows.
    await expect.element(window.getByRole("region", { name: "Signed out" })).toBeVisible();
    expect(banner().elements()).toHaveLength(1);

    // Leaving for sign-in would close the window, so it asks.
    await userEvent.click(window.getByRole("link", { name: "sign in" }));
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Discard" }));

    await expect.element(page.getByText("Your session ended. Sign in to continue.")).toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/mail/inbox" });
  });

  it("rolls back a star on a kept page and says why", async () => {
    const row = conversation(1);
    const router = await open("/compose", row);
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    await endSession(router);
    await expect.element(banner()).toBeVisible();

    const listed = page.getByRole("row", { name: /Subject 1,/ });
    await userEvent.hover(listed);
    await userEvent.click(listed.getByRole("button", { name: /star/i }));

    await expect.element(page.getByText(/Couldn't star/)).toBeVisible();
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");
  });

  it("says a page can't load while the compose window keeps its message", async () => {
    const row = conversation(1);
    const router = await open("/compose", row);
    const window = page.getByRole("region", { name: "New message" });
    await userEvent.type(window.getByRole("textbox", { name: "Subject" }), "Lunch");
    await endSession(router);
    await expect.element(banner()).toBeVisible();

    // A conversation the list doesn't hold, which its loader must read.
    await router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place: "inbox", conversationId: "00000000-0000-4000-8000-00000000ffff" },
    });

    await expect.element(page.getByRole("heading", { name: "You're signed out" })).toBeVisible();
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");
  });

  it.each([
    ["Registration", "/settings/registration", "Open registration"],
    ["System email", "/settings/system-email", "Tested"],
    ["Security", "/settings/security", "This browser"],
    ["Members", "/settings/members", "bo@example.com"],
    ["Connected accounts", "/settings/connected-accounts", "ana@example.com"],
  ] as const)(
    "leaves %s with no failure of its own while the page is kept",
    async (_, to, shown) => {
      // Given the page beside an unsent message, all its reads answered: a
      // read sent while the first one runs would join it and get no 401.
      const clock = fakeClock();
      const router = await openWithUnsent({ session: adminSession });
      await router.navigate({ to });
      const content = page.getByRole("main");
      await expect.element(content.getByText(shown, { exact: true })).toBeVisible();

      // When each of its reads finds the session ended.
      api.signedOut = true;
      await router.options.context.queryClient.refetchQueries({ type: "active" });

      // Then only the banner says so, over what the page showed.
      await expect.element(banner()).toBeVisible();
      await clock.advance(0);
      expect(content.getByRole("alert").query()).toBeNull();
      await expect.element(content.getByText(shown, { exact: true })).toBeVisible();
    },
  );

  it("opens sign-in without the message for a visitor who had no session", async () => {
    // The guard's own session read gets the 401, before any page draws.
    const router = await appRouter("/mail/inbox");

    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/mail/inbox" });
    expect(router.state.location.state.sessionEnded).toBeUndefined();
  });

  it("opens sign-in from Security, which says why and returns there", async () => {
    const server = fakeServer(memberSession);
    // Security's own reads: two-factor authentication off, one browser.
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    server.on("GET", "/api/v0/sessions", () => data(browsers));
    const router = await appRouter("/settings/security", server);
    await render(<RouterProvider router={router} />);
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();

    server.session = undefined;
    await router.options.context.queryClient.refetchQueries({ type: "active" });

    await expect.element(page.getByText("Your session ended. Sign in to continue.")).toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/settings/security" });
  });

  it("keeps Security with the compose window's message, and says no two-factor check failed", async () => {
    // Given
    const clock = fakeClock();
    const router = await open("/compose", conversation(1));
    api.server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    api.server.on("GET", "/api/v0/sessions", () => data(browsers));
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    await router.navigate({ to: "/settings/security" });
    const state = page.getByText("Off. Signing in needs only your password.");
    await expect.element(state).toBeVisible();

    // When
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetTOTPStatusQueryKey(),
    });

    // Then
    await expect.element(banner()).toBeVisible();
    // The page would say so as it draws the failed read, which a second of
    // the clock is well past.
    await clock.advance(1000);
    await expect.element(state).toBeVisible();
    expect(page.getByText(/Could not check two-factor authentication\./).query()).toBeNull();
  });

  it("opens sign-in from the Outbox, which says why and returns there", async () => {
    const row = conversation(1);
    const router = await open("/mail/outbox", row);
    await expect.element(page.getByRole("heading", { level: 1, name: "Outbox" })).toBeVisible();

    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({ type: "active" });

    await expect.element(page.getByText("Your session ended. Sign in to continue.")).toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/mail/outbox" });
  });

  it.each([
    {
      place: "in the member menu",
      address: "/mail/inbox",
      session: memberSession,
      menu: "ana@example.com",
      signOut: "Sign out",
    },
    {
      place: "on Security",
      address: "/settings/security",
      session: memberSession,
      menu: undefined,
      signOut: "Sign out of this browser",
    },
    {
      place: "on the two-factor setup card",
      address: "/two-factor-setup",
      session: setupSession,
      menu: undefined,
      signOut: "Sign out",
    },
  ])(
    "is not what a Sign out $place says, even when the session was already gone",
    async ({ address, session, menu, signOut }) => {
      // Given a page whose session ended with nothing noticing it yet.
      const router = await open(address, conversation(1), { session });
      if (menu) await userEvent.click(page.getByRole("button", { name: menu }));
      const button = page.getByRole("button", { name: signOut, exact: true });
      await expect.element(button).toBeEnabled();
      api.signedOut = true;

      // When the member signs out.
      await userEvent.click(button);

      // Then sign-in opens as after any Sign out.
      await expect.poll(() => router.state.location.pathname).toBe("/sign-in");
      await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
      expect(page.getByText("Your session ended. Sign in to continue.").query()).toBeNull();
    },
  );
});
