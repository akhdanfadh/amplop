import type { QueryClient } from "@tanstack/react-query";
import { RouterProvider, type AnyRouter } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import {
  getGetCurrentSessionQueryKey,
  getGetTOTPStatusQueryKey,
  getListConnectedAccountsQueryKey,
  getListSessionsQueryKey,
} from "@/api/generated/amplop";
import type {
  ConversationRow,
  CurrentSession,
  ListedMembers,
  ListedSession,
  ListedSessions,
  RegistrationSettings,
  TotpEnrollment,
  TotpStatus,
  WaitingBackupCodes,
} from "@/api/generated/model";
import { resetSession } from "@/api/session";
import { onUnauthorized } from "@/api/transport";
import { useUnsentWork } from "@/components/leave-warning";
import { answerPasswordDialog } from "@/features/identity/test/helpers";
import { cancelSetup, toCodes, toQr } from "@/features/identity/totp/test/helpers";
import { refreshNewest } from "@/features/mail/conversations/mail-data";
import { appRouter } from "@/test/app-router";
import { unreadMs } from "@/components/ui/alert-dialog";
import { fakeClock, type Clock } from "@/test/clock";
import { conversation, listedAccount, mailApi, message, type MailApi } from "@/test/mail-api";
import {
  adminSession,
  atGateway,
  codeEveryAnswer,
  data,
  fakeServer,
  held,
  keepSilent,
  lose,
  memberSession,
  problem,
} from "@/test/server";
import { fullSize, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import { wordsShown } from "@/test/words-shown";

// The tests of the one rule for a session that ends on an open page
// (watchSessionEnd, web/README.md "Routes"), through the app's own pages.

let api: MailApi;

const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};
const twoFactorOn: TotpStatus = {
  status: "on",
  backupCodesLeft: 10,
  backupCodesWaiting: false,
  offered: false,
};

/**
 * What replacing the backup codes answers.
 */
const newCodes: WaitingBackupCodes = {
  // Ten, as the contract asks.
  backupCodes: Array.from({ length: 10 }, (_, n) => `AAAA-BBBB${n}`),
  expiresAt: "2026-11-02T10:15:00Z",
  token: "replace-token",
};

/**
 * The session of an administrator without two-factor authentication, whom
 * the app sends to the setup card.
 */
const setupSession: CurrentSession = { ...adminSession, totpRequired: true };

/**
 * The signed-in browsers, this one alone.
 */
const browsers: ListedSessions = {
  maxSessions: 100,
  lastActiveDelaySeconds: 3600,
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

const otherBrowser: ListedSession = {
  ...browsers.sessions[0],
  id: "0193c8a0-0000-7000-8000-000000000002",
  browser: "Chrome",
  current: false,
};

/**
 * What starting two-factor setup answers.
 */
const enrollment: TotpEnrollment = {
  secret: "JBSWY3DPEHPK3PXP",
  uri: "otpauth://totp/amplop?secret=JBSWY3DPEHPK3PXP",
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
 * its router. The settings pages' reads are answered too, two-factor
 * authentication as twoFactor.
 */
async function open(
  address: string,
  row: ConversationRow,
  { width = fullSize.width, session = memberSession, twoFactor = twoFactorOff } = {},
) {
  await page.viewport(width, fullSize.height);
  api = mailApi([row], [listedAccount(1, "ana@example.com")]);
  api.server.session = session;
  api.server.on("GET", "/api/v0/totp", () => data(twoFactor));
  api.server.on("POST", "/api/v0/totp/backup-codes", () => data(newCodes));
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
 * findSessionEnded ends the session on the server, and has a page kept for
 * unsent work find out from a read, whichever page it is.
 */
async function findSessionEnded(router: Awaited<ReturnType<typeof appRouter>>): Promise<void> {
  api.signedOut = true;
  await router.options.context.queryClient.refetchQueries({
    queryKey: getListConnectedAccountsQueryKey(),
  });
  await expect.element(banner()).toBeVisible();
}

/**
 * changeSystemEmail opens System email's form and types another From name.
 */
async function changeSystemEmail(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "Edit settings" }));
  await userEvent.fill(page.getByRole("textbox", { name: "From name" }), "amplop team");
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
 * What Sign out would ask about UnsentPart's work.
 */
const partText = {
  title: "Sign out and discard this?",
  description: "It will be lost.",
  stay: "Stay",
  leave: "Sign out",
  leaveVariant: "destructive",
} as const;

/**
 * UnsentPart is a part of the page that holds unsent work.
 */
function UnsentPart(): null {
  useUnsentWork(partText, "stay");
  return null;
}

/**
 * banner returns the banner that says the session ended. It is in a live
 * region, so a screen reader announces it (DESIGN.md "Banners").
 */
const banner = () => page.getByRole("status").getByRole("region", { name: "Signed out" });

/**
 * enterReplacementCode opens the two-factor page's form for new backup codes
 * and types the code it asks for.
 */
async function enterReplacementCode(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "Replace backup codes" }));
  await userEvent.keyboard("123456");
}

/**
 * expectSessionEnded waits for sign-in as the end of the session at address
 * opens it: it says so, and returns there afterwards.
 */
async function expectSessionEnded(router: AnyRouter, address: string): Promise<void> {
  await expect
    .element(page.getByText("You've been signed out. Sign in to continue."))
    .toBeVisible();
  expect(router.state.location.search).toEqual({ redirect: address });
}

/**
 * wordsSinceEnd returns a function that returns the words the page showed since
 * the app first heard that the session ended.
 */
function wordsSinceEnd(): () => string[] {
  let words: string[] | undefined;
  onTestFinished(
    onUnauthorized(() => {
      words ??= wordsShown();
    }),
  );
  return () => words ?? [];
}

/**
 * pagesBeforeSignIn returns those of words that are neither sign-in's nor say
 * that it waits.
 */
const pagesBeforeSignIn = (words: string[]) =>
  words.filter((shown) => !/^$|^Loading\.\.\.$|Sign in to amplop/.test(shown));

const created = 201;
const noContent = 204;
const unauthorized = 401;
const fault = 500;

/**
 * noSession is the server's answer to a request without a session.
 */
const noSession = () => problem(unauthorized, "/api/v0/problems/unauthenticated");

/**
 * holdSignOut has the server end the session as Sign out reaches it, which
 * resolves ended, and keep back what answer returns until the test resolves
 * answered.
 */
function holdSignOut(answer = () => new Response(null, { status: noContent })) {
  const ended = held();
  const answered = held();
  api.server.once("DELETE", "/api/v0/sessions/current", async () => {
    api.signedOut = true;
    ended.resolve();
    await answered.promise;
    return answer();
  });
  return { ended, answered };
}

/**
 * askWithPassword sends the setup card's password, and returns once the card
 * shows the failure.
 */
async function askWithPassword(): Promise<void> {
  await userEvent.fill(page.getByLabelText("Password", { exact: true }), "correct horse battery");
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect.element(page.getByRole("alert")).toBeVisible();
}

/**
 * confirm presses action in the dialog that asks a question, once it takes
 * presses.
 */
async function confirm(action: string, clock: Clock): Promise<void> {
  const button = page.getByRole("alertdialog").getByRole("button", { name: action });
  await expect.element(button).toBeVisible();
  await clock.advance(0);
  await clock.advance(unreadMs);
  await userEvent.click(button);
}

/**
 * expectSignedOut waits for sign-in as a pressed Sign out opens it: with no
 * word that the session ended, and no page to return to.
 */
async function expectSignedOut(router: AnyRouter): Promise<void> {
  await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
  expect(router.state.location.search).toEqual({});
  expect(page.getByText("You've been signed out. Sign in to continue.").query()).toBeNull();
}

describe("the page of a session that ended by itself", () => {
  it.each([
    { from: "the Inbox", address: "/mail/inbox", title: "Inbox", content: "Subject 1" },
    { from: "Security", address: "/settings/security", title: "Security", content: "This browser" },
    { from: "Members", address: "/settings/members", title: "Members", content: "bo@example.com" },
  ])(
    "never shows again while sign-in waits to hear who is signed in, from $from",
    async ({ address, title, content }) => {
      // Given a page with nothing unsent, and amplop silent on who is signed
      // in.
      const router = await open(address, conversation(1), { session: adminSession });
      const heading = page.getByRole("heading", { level: 1, name: title });
      await expect.element(heading).toBeVisible();
      await expect.element(page.getByText(content, { exact: true })).toBeVisible();
      const who = keepSilent("/api/v0/sessions/current");
      const words = wordsSinceEnd();

      // When the accounts, which every page's sidebar shows, are read again.
      api.signedOut = true;
      await router.options.context.queryClient.refetchQueries({
        queryKey: getListConnectedAccountsQueryKey(),
      });

      // Then
      await expect.element(heading).not.toBeInTheDocument();
      await expect.element(page.getByText("Loading...", { exact: true })).toBeVisible();
      who.resolve();
      await expectSessionEnded(router, address);
      expect(pagesBeforeSignIn(words())).toEqual([]);
    },
  );

  it("never shows again once a pressed write finds that the session ended", async () => {
    // Given a write on its way, and amplop silent on who is signed in.
    const router = await open("/settings/members", conversation(1), { session: adminSession });
    const answered = held();
    api.server.on("POST", "/api/v0/members/{id}/deactivate", async () => {
      await answered.promise;
      return noSession();
    });
    await userEvent.click(page.getByRole("button", { name: "Deactivate" }));
    const dialog = page.getByRole("alertdialog");
    await userEvent.click(dialog.getByRole("button", { name: "Deactivate member" }));
    await expect.element(dialog.getByRole("button", { name: "Deactivating..." })).toBeVisible();
    const who = keepSilent("/api/v0/sessions/current");
    api.signedOut = true;
    const words = wordsSinceEnd();

    // When
    answered.resolve();

    // Then
    await expect.element(dialog).not.toBeInTheDocument();
    who.resolve();
    await expectSessionEnded(router, "/settings/members");
    expect(pagesBeforeSignIn(words())).toEqual([]);
  });
});

describe("an ended session", () => {
  it("opens sign-in, which says why and returns here, with nothing to lose", async () => {
    const row = conversation(1);
    const router = await open("/mail/inbox", row);
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();

    await endSession(router);

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/mail/inbox" });
  });

  it("opens the Inbox for a member who signed in again in another tab before an older request was answered", async () => {
    // Given
    const router = await open("/settings/security", conversation(1));
    await expect.element(page.getByText("This browser", { exact: true })).toBeVisible();
    // The answer speaks of the cookie its request carried, from before.
    api.server.once("GET", "/api/v0/connected-accounts", noSession);

    // When
    await router.options.context.queryClient.refetchQueries({
      queryKey: getListConnectedAccountsQueryKey(),
    });

    // Then
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
    expect(router.state.location.href).toBe("/mail/inbox");
  });

  it.each([
    {
      part: "guard",
      before: (client: QueryClient) => {
        void client.invalidateQueries({
          queryKey: getGetCurrentSessionQueryKey(),
          refetchType: "none",
        });
      },
    },
    {
      part: "loader",
      before: (client: QueryClient) =>
        client.removeQueries({ queryKey: getListConnectedAccountsQueryKey() }),
    },
  ])(
    "opens sign-in, which returns to the page a link leads to, when its $part finds the end",
    async ({ before }) => {
      // Given a page whose session ended with nothing noticing it yet, and the
      // next page's read to be sent again.
      const router = await open("/settings/security", conversation(1));
      await expect.element(page.getByText("This browser", { exact: true })).toBeVisible();
      before(router.options.context.queryClient);
      api.signedOut = true;

      // When
      await userEvent.click(page.getByRole("link", { name: "Connected accounts" }));

      // Then
      await expectSessionEnded(router, "/settings/connected-accounts");
    },
  );

  it("opens sign-in over an open form with nothing changed", async () => {
    // Given
    const router = await open("/settings/system-email", conversation(1), {
      session: adminSession,
    });
    await userEvent.click(page.getByRole("button", { name: "Edit settings" }));
    await expect.element(page.getByRole("textbox", { name: "From address" })).toBeVisible();

    // When
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getListConnectedAccountsQueryKey(),
    });

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/settings/system-email" });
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

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: `/mail/inbox/${row.id}` });
  });

  it("is not what a member finds who discards their message while the session lives", async () => {
    // Given
    const router = await openWithUnsent();
    await router.navigate({ to: "/settings/security" });

    // When
    await userEvent.click(page.getByRole("button", { name: "Discard" }));
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Discard" }));

    // Then
    await expect.element(unsent()).not.toBeInTheDocument();
    expect(router.latestLocation.pathname).toBe("/settings/security");
  });

  it("keeps the page whose unsent work moves to a part drawn anew", async () => {
    // Given a page kept for the work of a part beside it.
    const router = await open("/settings/security", conversation(1));
    await expect.element(page.getByText("This browser", { exact: true })).toBeVisible();
    const beside = await render(<UnsentPart key="before" />);
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getListConnectedAccountsQueryKey(),
    });
    await expect.element(banner()).toBeVisible();

    // When another part takes its place, and the work with it.
    await beside.rerender(<UnsentPart key="after" />);
    await twoFrames();

    // Then
    expect(router.latestLocation.pathname).toBe("/settings/security");
    await expect.element(banner()).toBeVisible();
  });

  it("keeps the compose window's message on a phone, saying so in the window", async () => {
    const row = conversation(1);
    const router = await open("/compose", row, { width: phoneSize.width });
    const window = page.getByRole("dialog");
    await userEvent.type(window.getByRole("textbox", { name: "Subject" }), "Lunch");

    await endSession(router);

    // In the window, which covers the frame's place for it; only one shows.
    await expect.element(window.getByRole("region", { name: "Signed out" })).toBeVisible();
    expect(banner().elements()).toHaveLength(1);

    // Leaving for sign-in would close the window, so it asks.
    await userEvent.click(window.getByRole("link", { name: "sign in" }));
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Discard" }));

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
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

  it("asks nothing about the session as a kept page reads a conversation ahead", async () => {
    // Given a page whose own read of the session found it ended.
    const row = conversation(1);
    const clock = fakeClock();
    const router = await openWithUnsent();
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });
    await expect.element(banner()).toBeVisible();
    const before = api.server.requests.length;

    // When the pointer rests on its row (useRestIntent's restMs).
    await userEvent.hover(page.getByRole("row", { name: /Subject 1,/ }));
    await clock.advance(100);

    // Then another read of the session could only get a 401.
    const asked = () => api.server.requests.slice(before).map(({ path }) => path);
    await expect.poll(asked).toContain(`/api/v0/conversations/${row.id}`);
    expect(asked()).not.toContain("/api/v0/sessions/current");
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

  it("says the two-factor page can't load when its first read finds the session ended", async () => {
    // Given a page kept for the message in the compose window.
    const router = await openWithUnsent();
    api.server.on("GET", "/api/v0/totp", noSession);

    // When
    await router.navigate({ to: "/settings/security/two-factor" });

    // Then
    await expect.element(banner()).toBeVisible();
    await expect.element(page.getByRole("heading", { name: "You're signed out" })).toBeVisible();
    expect(page.getByRole("button", { name: "Try again" }).query()).toBeNull();
    await expect.element(unsent()).toHaveValue("Lunch");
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

  it.each([
    ["the signed-in browsers", "/settings/security", "/api/v0/sessions"],
    ["two-factor authentication", "/settings/security", "/api/v0/totp"],
    ["a conversation", `/mail/inbox/${conversation(1).id}`, "/api/v0/conversations/{id}"],
    ["a search", "/mail/search?q=lunch", "/api/v0/conversations/search"],
  ] as const)(
    "says no failure of its own as %s, never read before, is read again",
    async (_, address, path) => {
      // Given a page beside an unsent message, whose first read finds the
      // session ended.
      const clock = fakeClock();
      const router = await openWithUnsent();
      const client = router.options.context.queryClient;
      api.server.on("GET", path, async () => {
        // An answer takes a moment, and failures are told apart by their time
        // (useReadFailure): a conversation is read twice as it opens.
        await clock.advance(1);
        return noSession();
      });
      await router.navigate({ href: address });
      await expect.element(banner()).toBeVisible();
      // The page draws that failure, which it keeps from then on.
      await expect.poll(() => client.isFetching()).toBe(0);
      await clock.advance(0);
      const again = held();
      api.server.on("GET", path, () => {
        again.resolve();
        return new Promise<Response>(() => {});
      });

      // When it is read again, e.g. as the member comes back to the window.
      void client.refetchQueries({ type: "active" });
      await again.promise;

      // Then only the banner says so.
      await clock.advance(0);
      expect(page.getByRole("alert").elements()).toEqual([]);
      await expect.element(banner()).toBeVisible();
    },
  );

  it("answers a save of system email on a kept page with the banner's link, and asks for no password", async () => {
    // Given changed settings on a page kept signed out.
    const router = await openWithUnsent({ session: adminSession });
    await userEvent.click(page.getByRole("button", { name: "Minimise" }));
    await router.navigate({ to: "/settings/system-email" });
    await changeSystemEmail();
    await findSessionEnded(router);
    const sent = api.server.requests.length;
    const signIn = banner().getByRole("link", { name: "sign in" });

    // The first press has moved focus to the link; the second finds it there.
    await userEvent.click(page.getByRole("button", { name: "Save only" }));
    await expect.element(signIn).toHaveFocus();

    // When
    await userEvent.click(page.getByRole("button", { name: "Save only" }));

    // Then
    await expect.element(signIn).toHaveFocus();
    // Its ring answers the press, also after a click.
    expect(signIn.element().matches(":focus-visible")).toBe(true);
    expect(page.getByRole("dialog", { name: /\?$/u }).query()).toBeNull();
    await expect
      .element(signIn)
      .toHaveAccessibleDescription(/^You're signed out, so changes here can't be saved\./u);
    expect(api.server.requests).toHaveLength(sent);
  });

  it("closes the question for a password when it is found out meanwhile, and gives focus back", async () => {
    // Given
    const router = await openWithUnsent({ session: adminSession });
    await userEvent.click(page.getByRole("button", { name: "Minimise" }));
    await router.navigate({ to: "/settings/system-email" });
    await changeSystemEmail();
    const button = page.getByRole("button", { name: "Save only" });
    await userEvent.click(button);
    const dialog = page.getByRole("dialog", { name: "Save the system email settings?" });
    await expect.element(dialog).toBeVisible();

    // When
    await findSessionEnded(router);

    // Then
    await expect.element(dialog).not.toBeInTheDocument();
    await expect.element(button).toHaveFocus();
  });

  it("keeps the question for a password open while what it sent has no answer yet", async () => {
    // Given
    const router = await openWithUnsent({ session: adminSession });
    api.server.once("PUT", "/api/v0/system-email", () => new Promise<Response>(() => {}));
    await userEvent.click(page.getByRole("button", { name: "Minimise" }));
    await router.navigate({ to: "/settings/system-email" });
    await changeSystemEmail();
    await userEvent.click(page.getByRole("button", { name: "Save only" }));
    const dialog = page.getByRole("dialog", { name: "Save the system email settings?" });
    await answerPasswordDialog("Save only");
    await expect.element(dialog.getByRole("button", { name: "Saving..." })).toBeVisible();

    // When
    await findSessionEnded(router);

    // Then
    // A dialog that closed would have begun to fade by now.
    await twoFrames();
    await expect.element(dialog).toBeVisible();
    expect(document.querySelector("[data-exiting]")).toBeNull();
  });

  it.each([
    {
      write: "Deactivate",
      address: "/settings/members",
      options: { session: adminSession },
      press: async () => {
        await userEvent.click(page.getByRole("button", { name: "Deactivate" }));
        await userEvent.click(
          page.getByRole("alertdialog").getByRole("button", { name: "Deactivate member" }),
        );
      },
    },
    {
      write: "Open registration",
      address: "/settings/registration",
      options: { session: adminSession },
      press: async () => {
        await userEvent.click(page.getByRole("button", { name: "Open registration" }));
        await userEvent.click(
          page.getByRole("alertdialog").getByRole("button", { name: "Open registration" }),
        );
      },
    },
    {
      write: "Send verification link",
      address: "/settings/security",
      options: { session: { ...memberSession, emailVerified: false } },
      press: () => userEvent.click(page.getByRole("button", { name: "Send verification link" })),
    },
    {
      write: "Sign out of another browser",
      address: "/settings/security",
      options: {},
      press: () =>
        userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }).last()),
    },
    {
      write: "Sign out of all other browsers",
      address: "/settings/security",
      options: {},
      press: async () => {
        await userEvent.click(page.getByRole("button", { name: "Sign out of all other browsers" }));
        await userEvent.click(
          page.getByRole("alertdialog").getByRole("button", { name: "Sign out of other browsers" }),
        );
      },
    },
    {
      write: "Cancel setup",
      address: "/settings/security/two-factor",
      options: {},
      before: toQr,
      press: cancelSetup,
    },
    {
      write: "I've saved these codes",
      address: "/settings/security/two-factor",
      options: {},
      before: () => toQr().then(toCodes),
      press: () => userEvent.click(page.getByRole("button", { name: "I've saved these codes" })),
    },
  ])("says why $write failed on a kept page", async ({ address, options, before, press }) => {
    // Given the page, kept for an unsent message, over a server that gives
    // every answer a code.
    const router = await openWithUnsent(options);
    codeEveryAnswer("req-7");
    await userEvent.click(page.getByRole("button", { name: "Minimise" }));
    api.server.on("GET", "/api/v0/sessions", () =>
      data({ ...browsers, sessions: [...browsers.sessions, otherBrowser] }),
    );
    api.server.on("POST", "/api/v0/totp", () => data(enrollment, created));
    api.server.on("POST", "/api/v0/totp/enrollment/code", () => data(newCodes));
    await router.navigate({ href: address });
    await before?.();
    // Not endSession: the mail list may be long gone, and only its reads
    // would find out.
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getListConnectedAccountsQueryKey(),
    });
    await expect.element(banner()).toBeVisible();

    // When
    await press();

    // Then it says so with no code: there is no fault to report.
    await expect.element(page.getByRole("alert")).toMatchTextContent("It failed.");
    expect(page.getByText(/^Code for reporting this problem/).query()).toBeNull();
  });

  it.each([
    {
      finder: "the session read",
      // A backup code was used in another browser since the page opened.
      before: async (client: QueryClient) => {
        api.server.on("GET", "/api/v0/totp", () => data({ ...twoFactorOn, backupCodesLeft: 9 }));
        await client.refetchQueries({ queryKey: getGetTOTPStatusQueryKey() });
      },
      findOut: (client: QueryClient) =>
        client.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() }),
      shown: () => page.getByText("9 of 10 backup codes left."),
    },
    {
      finder: "a write",
      before: enterReplacementCode,
      findOut: () => userEvent.click(page.getByRole("button", { name: "Continue" })),
      shown: () => page.getByRole("textbox", { name: "Authenticator code" }),
    },
    {
      finder: "saving new backup codes",
      before: async () => {
        await enterReplacementCode();
        await userEvent.click(page.getByRole("button", { name: "Continue" }));
      },
      findOut: () => userEvent.click(page.getByRole("button", { name: "I've saved these codes" })),
      shown: () => page.getByRole("list", { name: "Backup codes" }),
    },
  ])(
    "opens Security beside the unsent message, once $finder finds it and a late answer says two-factor is off",
    async ({ before, findOut, shown }) => {
      // Given the page with two-factor on, beside an unsent message, and a
      // read answered after another tab turned two-factor off, still on its
      // way when that tab signs out.
      const router = await openWithUnsent({ twoFactor: twoFactorOn });
      const client = router.options.context.queryClient;
      await router.navigate({ to: "/settings/security/two-factor" });
      const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
      await expect.element(turnOff).toBeVisible();
      await before(client);
      await expect.element(shown()).toBeVisible();
      const late = held();
      const asked = held();
      api.server.once("GET", "/api/v0/totp", async () => {
        asked.resolve();
        await late.promise;
        return data(twoFactorOff);
      });
      const read = client.refetchQueries({ queryKey: getGetTOTPStatusQueryKey() });
      await asked.promise;
      api.signedOut = true;
      await findOut(client);
      await expect.element(banner()).toBeVisible();
      await expect.element(turnOff).toBeVisible();

      // When that answer arrives.
      late.resolve();
      await read;

      // Then Security says so, as it does while signed in, and the message
      // stays to copy.
      await expect
        .element(page.getByText(/^Two-factor authentication is off\. Remove the amplop entry/))
        .toBeVisible();
      expect(router.state.location.pathname).toBe("/settings/security");
      await expect.element(banner()).toBeVisible();
      await expect.element(unsent()).toHaveValue("Lunch");
    },
  );

  it.each([
    {
      why: "the session's own read found it ended",
      before: async (client: QueryClient) => {
        api.signedOut = true;
        await client.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });
        await expect.element(banner()).toBeVisible();
      },
    },
    {
      // A write marked the session out of date, so the guard reads it.
      why: "only the page's guard finds it ended",
      before: async (client: QueryClient) => {
        await client.invalidateQueries({
          queryKey: getGetCurrentSessionQueryKey(),
          refetchType: "none",
        });
        api.signedOut = true;
      },
    },
  ])("keeps an unsent message when the member opens another page and $why", async ({ before }) => {
    // Given Security beside the message, the accounts already read.
    const router = await openWithUnsent();
    await router.navigate({ to: "/settings/connected-accounts" });
    await router.navigate({ to: "/settings/security" });
    await expect.element(page.getByText("This browser", { exact: true })).toBeVisible();
    await before(router.options.context.queryClient);

    // When the member opens the accounts.
    await userEvent.click(page.getByRole("link", { name: "Connected accounts" }));

    // Then they open under the banner, beside the message.
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();
    await expect.element(banner()).toBeVisible();
    await expect.element(unsent()).toHaveValue("Lunch");
  });

  it("keeps an unsent message when the member opens another page and amplop can't be reached", async () => {
    // Given Security beside the message, its last read of the session lost.
    const router = await openWithUnsent();
    await router.navigate({ to: "/settings/connected-accounts" });
    await router.navigate({ to: "/settings/security" });
    await expect.element(page.getByText("This browser", { exact: true })).toBeVisible();
    api.server.on("GET", "/api/v0/sessions/current", () => lose());
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });

    // When the member opens the accounts, and that read is lost too.
    await userEvent.click(page.getByRole("link", { name: "Connected accounts" }));

    // Then they open, beside the message.
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();
    await expect.element(unsent()).toHaveValue("Lunch");
  });

  it("opens a page the tab already read from memory, also once its own read failed", async () => {
    // Given the accounts, kept, their last read a 401.
    const router = await openWithUnsent();
    await router.navigate({ to: "/settings/security" });
    await router.navigate({ to: "/settings/connected-accounts" });
    const account = page.getByRole("main").getByText("ana@example.com", { exact: true });
    await expect.element(account).toBeVisible();
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({ type: "active" });
    await expect.element(banner()).toBeVisible();

    // When the member leaves them and comes back.
    await userEvent.click(page.getByRole("link", { name: "Security" }));
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    await userEvent.click(page.getByRole("link", { name: "Connected accounts" }));

    // Then they show what the tab read.
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();
    await expect.element(account).toBeVisible();
  });

  it("leaves an unsent message on Security too when two-factor turns out off while a Sign out waits, whose answer is then lost", async () => {
    // Given a turn-off whose answer is slow, then a Sign out whose answer
    // is, the page's read of the session refused in between, and then the
    // turn-off answered.
    const clock = fakeClock();
    const router = await openWithUnsent({ twoFactor: twoFactorOn });
    const client = router.options.context.queryClient;
    await router.navigate({ to: "/settings/security/two-factor" });
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
    const off = held();
    const asked = held();
    api.server.once("POST", "/api/v0/totp/disable", async () => {
      asked.resolve();
      await off.promise;
      return data(twoFactorOff);
    });
    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");
    await userEvent.click(turnOff);
    await asked.promise;
    const { ended, answered } = holdSignOut(lose);
    await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));
    await confirm("Sign out", clock);
    await ended.promise;
    await client.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });
    off.resolve();
    await expect
      .element(page.getByText(/^Two-factor authentication is off\. Remove/))
      .toBeVisible();

    // When the Sign out's answer is lost.
    answered.resolve();

    // Then sign-in opens as after any Sign out, since the session has ended.
    await expectSignedOut(router);
  });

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

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/settings/security" });
  });

  it("opens sign-in over new backup codes, which only a signed-in member can make work", async () => {
    // Given
    const options = { twoFactor: twoFactorOn };
    const router = await open("/settings/security/two-factor", conversation(1), options);
    await enterReplacementCode();
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();

    // When
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({ type: "active" });

    // Then
    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/settings/security/two-factor" });
  });

  it("keeps Security with the compose window's message, and says no two-factor check failed", async () => {
    // Given
    const clock = fakeClock();
    const router = await open("/compose", conversation(1));
    api.server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    api.server.on("GET", "/api/v0/sessions", () => data(browsers));
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    await router.navigate({ to: "/settings/security" });
    const state = page.getByText("Anyone who knows your password can sign in.");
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
    expect(page.getByText(/Couldn't check two-factor authentication\./).query()).toBeNull();
  });

  // Who ended the session is what nobody knows: it can be someone else.
  it("doesn't say on Security, kept with a message, that no other browsers are signed in once the list's reads failed", async () => {
    // Given this browser alone, and a read of the list that failed later: equal
    // times would count as one that worked.
    const clock = fakeClock();
    const router = await openWithUnsent();
    await router.navigate({ to: "/settings/security" });
    const none = page.getByText("No other browsers are signed in.");
    await expect.element(none).toBeVisible();
    await clock.advance(1000);
    api.server.once("GET", "/api/v0/sessions", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );
    const { queryClient } = router.options.context;
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    await expect.element(none).not.toBeInTheDocument();

    // When
    api.signedOut = true;
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(banner()).toBeVisible();
    await expect
      .element(page.getByText(/Couldn't load signed-in browsers\./))
      .not.toBeInTheDocument();
    expect(none.query()).toBeNull();
  });

  it.each([
    { how: "is refused", answer: noSession, says: "It failed." },
    {
      how: "gets no answer",
      answer: () => lose(),
      says: "Other browsers might still be signed in. Try again.",
    },
  ])(
    "keeps the question of all other browsers, with why, when it $how on a kept page that never read the list",
    async ({ answer, says }) => {
      // Given a page kept for an unsent message, whose list can't be read, and a
      // session that has ended since.
      const router = await openWithUnsent();
      await userEvent.click(page.getByRole("button", { name: "Minimise" }));
      api.server.on("GET", "/api/v0/sessions", () =>
        problem(fault, "/api/v0/problems/internal-error"),
      );
      await router.navigate({ to: "/settings/security" });
      const unread = page.getByText(/Couldn't load signed-in browsers\./);
      await expect.element(unread).toBeVisible();
      api.signedOut = true;
      atGateway("DELETE", "/api/v0/sessions/others", answer);
      await userEvent.click(page.getByRole("button", { name: "Sign out of all other browsers" }));
      const question = page.getByRole("alertdialog", { name: "Sign out of all other browsers?" });

      // When
      await userEvent.click(question.getByRole("button", { name: "Sign out of other browsers" }));

      // Then, also once the list's next read finds that the session has ended.
      await expect.element(unread).not.toBeInTheDocument();
      await expect.element(question.getByRole("alert")).toMatchTextContent(says);
    },
  );

  it("offers Sign out of this browser on a kept page that never read the list", async () => {
    // Given
    const router = await openWithUnsent();
    api.server.on("GET", "/api/v0/sessions", noSession);

    // When
    await router.navigate({ to: "/settings/security" });

    // Then
    await expect.element(banner()).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "Sign out of this browser" }))
      .toBeVisible();
  });

  it("opens sign-in from the Outbox, which says why and returns there", async () => {
    const row = conversation(1);
    const router = await open("/mail/outbox", row);
    await expect.element(page.getByRole("heading", { level: 1, name: "Outbox" })).toBeVisible();

    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({ type: "active" });

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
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
      signOut: "Sign out",
    },
    {
      place: "on the two-factor setup card",
      address: "/two-factor-setup",
      session: setupSession,
      menu: undefined,
      signOut: "Not now? Sign out",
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
      expect(page.getByText("You've been signed out. Sign in to continue.").query()).toBeNull();
    },
  );

  it.each([
    {
      place: "in the member menu",
      address: "/mail/inbox",
      session: memberSession,
      menu: "ana@example.com",
      signOut: "Sign out",
      ask: (client: QueryClient) => client.refetchQueries({ type: "active" }),
    },
    {
      place: "on Security",
      address: "/settings/security",
      session: memberSession,
      menu: undefined,
      signOut: "Sign out",
      ask: (client: QueryClient) => client.refetchQueries({ type: "active" }),
    },
    {
      place: "on the two-factor setup card",
      address: "/two-factor-setup",
      session: setupSession,
      menu: undefined,
      signOut: "Not now? Sign out",
      ask: askWithPassword,
    },
  ])(
    "is not what another request finds while a Sign out $place waits, which alone leaves the page",
    async ({ address, session, menu, signOut, ask }) => {
      // Given a Sign out that ended the session and still waits for its answer.
      const clock = fakeClock();
      const router = await open(address, conversation(1), { session });
      const { ended, answered } = holdSignOut();
      if (menu) await userEvent.click(page.getByRole("button", { name: menu }));
      await userEvent.click(page.getByRole("button", { name: signOut, exact: true }));
      await ended.promise;

      // When another request finds no session.
      await ask(router.options.context.queryClient);

      // Then the page stays until the Sign out is answered, which opens
      // sign-in as any Sign out does. It would leave as it hears of the
      // other request's 401, which a second of the clock is well past.
      await clock.advance(1000);
      await expect.poll(() => router.state.status).toBe("idle");
      expect(router.state.location.pathname).toBe(address);
      answered.resolve();
      await expectSignedOut(router);
    },
  );

  it("is not what a second Sign out says after the first one's answer was lost", async () => {
    // Given a Sign out that ended the session, another request that found no
    // session meanwhile, and then the Sign out's answer lost, with that of the
    // look at the session after it.
    const router = await open("/two-factor-setup", conversation(1), { session: setupSession });
    const { ended, answered } = holdSignOut(lose);
    const signOut = page.getByRole("button", { name: "Not now? Sign out", exact: true });
    await userEvent.click(signOut);
    await ended.promise;
    await askWithPassword();
    // Checked here: sign-in can load slowly, with this page still shown.
    expect(router.state.location.pathname).toBe("/two-factor-setup");
    atGateway("GET", "/api/v0/sessions/current", lose);
    answered.resolve();
    // The button has its name back once the Sign out failed.
    await expect.element(signOut).toBeVisible();

    // When the member presses it again.
    await userEvent.click(signOut);

    // Then sign-in opens as after any Sign out.
    await expectSignedOut(router);
  });

  it("is what the next request finds after a Sign out failed", async () => {
    // Given a Sign out that ended the session, but whose answer was lost, with
    // that of the look at the session after it.
    const router = await open("/mail/inbox", conversation(1));
    atGateway("GET", "/api/v0/sessions/current", lose);
    const { answered } = holdSignOut(lose);
    answered.resolve();
    await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));
    await expect.element(page.getByText("You might still be signed in")).toBeVisible();

    // When the list's refresh finds no session.
    await refreshNewest(router.options.context.queryClient);

    // Then sign-in opens, which says why and returns here.
    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/mail/inbox" });
  });

  it("is what Security finds by itself after a Sign out failed", async () => {
    // Given a Sign out that ended the session, a return to the tab meanwhile,
    // and nothing that says how the Sign out went.
    const router = await open("/settings/security", conversation(1));
    const { ended, answered } = holdSignOut(lose);
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));
    await ended.promise;
    window.dispatchEvent(new Event("visibilitychange"));
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    atGateway("GET", "/api/v0/sessions/current", lose);

    // When
    answered.resolve();

    // Then
    await expectSessionEnded(router, "/settings/security");
  });

  it.each(["still runs", "failed"])(
    "is what Security finds by itself after a Sign out failed, where its first check of the session %s",
    async (check) => {
      // Given Security reading its session afresh (resetSession), a Sign out that
      // ended the session, that check's 401 meanwhile, and nothing that says how
      // the Sign out went.
      const router = await open("/settings/security", conversation(1));
      const client = router.options.context.queryClient;
      await expect
        .element(page.getByRole("button", { name: "Sign out", exact: true }))
        .toBeVisible();
      await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
      const read = held();
      api.server.once("GET", "/api/v0/sessions/current", async () => {
        if (check === "failed") return problem(fault, "/api/v0/problems/internal-error");
        await read.promise;
        return noSession();
      });
      void resetSession(client);
      await expect
        .element(
          page.getByText(
            check === "failed"
              ? /Couldn't check if you're signed in\./
              : "Checking if you're signed in...",
          ),
        )
        .toBeInTheDocument();
      const { ended, answered } = holdSignOut(lose);
      await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));
      await ended.promise;
      if (check === "failed") window.dispatchEvent(new Event("visibilitychange"));
      read.resolve();
      await expect.poll(() => client.isFetching()).toBe(0);
      atGateway("GET", "/api/v0/sessions/current", lose);

      // When
      answered.resolve();

      // Then
      await expectSessionEnded(router, "/settings/security");
    },
  );

  it("keeps a page opened while a Sign out waits, which says it can't load", async () => {
    // Given a Sign out that ended the session and still waits for its answer.
    const router = await open("/mail/inbox", conversation(1));
    const { ended, answered } = holdSignOut();
    await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));
    await ended.promise;

    // When a page is opened that must read something first.
    await router.navigate({ to: "/settings/connected-accounts" });

    // Then it says why it can't, until the Sign out is answered.
    await expect.element(page.getByRole("heading", { name: "You're signed out" })).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/connected-accounts");
    answered.resolve();
    await expectSignedOut(router);
  });

  it("puts up no banner over unsent work while a Sign out waits", async () => {
    // Given an unsent message, and a Sign out the member chose over it, which
    // ended the session and still waits for its answer.
    const clock = fakeClock();
    const router = await openWithUnsent();
    const { ended, answered } = holdSignOut();
    await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));
    await confirm("Sign out", clock);
    await ended.promise;

    // When the list's refresh finds no session.
    await refreshNewest(router.options.context.queryClient);

    // Then nothing says so, and the Sign out leaves the page once answered.
    await clock.advance(1000);
    expect(banner().query()).toBeNull();
    await expect.element(unsent()).toHaveValue("Lunch");
    answered.resolve();
    await expectSignedOut(router);
  });

  it("stays on a kept page whose unsent work is discarded while a Sign out waits", async () => {
    // Given an unsent message on a page kept once the session had ended, and
    // a Sign out the member chose over it on Security. Only that one read says
    // the session is gone, since the fake server holds no answer without one.
    const clock = fakeClock();
    const router = await openWithUnsent();
    await router.navigate({ to: "/settings/security" });
    api.server.once("GET", "/api/v0/conversations", noSession);
    await refreshNewest(router.options.context.queryClient);
    await expect.element(banner()).toBeVisible();
    const { ended, answered } = holdSignOut(noSession);
    await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }).last());
    await confirm("Sign out", clock);
    await ended.promise;

    // When the member goes Back to mail, which takes the question that waits
    // with it, and discards the message.
    router.history.back();
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    await userEvent.click(page.getByRole("button", { name: "Discard" }));
    await confirm("Discard", clock);
    await expect.element(unsent()).not.toBeInTheDocument();

    // Then the page stays until the Sign out is answered. It would leave as
    // the message goes, which a second of the clock is well past.
    await clock.advance(1000);
    await expect.poll(() => router.state.status).toBe("idle");
    expect(router.state.location.pathname).toBe("/mail/inbox");
    answered.resolve();
    await expectSignedOut(router);
  });
});
