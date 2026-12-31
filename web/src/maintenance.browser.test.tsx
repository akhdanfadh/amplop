import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getCurrentSession } from "@/api/generated/amplop";
import type { CurrentSession, SignInResult, TotpStatus } from "@/api/generated/model";
import { sessionFreshMs } from "@/api/session";
import { askMaintenanceMs, currentReadiness } from "@/api/updating";
import { unseenMs } from "@/components/hold-until-seen";
import { toQr, totpApi } from "@/features/identity/totp/test/helpers";
import { buildRouter } from "@/router";
import { appRouter } from "@/test/app-router";
import { fakeClock, seconds, type Clock } from "@/test/clock";
import { conversation, listedAccount, mailApi, message, type MailApi } from "@/test/mail-api";
import { rememberQueryClient } from "@/test/query-client";
import {
  adminSession,
  copyThatUpdates,
  data,
  held,
  keptOutSession,
  lose,
  memberSession,
  onHoldDetail,
  problem,
} from "@/test/server";
import { takesMessages, typeMessage } from "@/test/typed-message";
import { fullSize, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";

// The tests of what a tab does while maintenance keeps its member out
// (web/README.md "While maintenance keeps a member out"), through the app's own
// pages. The page Maintenance and the banner's words have tests of their own.

const inbox = "/mail/inbox";
const conversationPage = `${inbox}/${conversation(1).id}`;
const created = 201;
const noContent = 204;
const fault = 500;
const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: false,
};

const codeNext: SignInResult = { step: "totp" };
const complete: SignInResult = { step: "complete" };

/**
 * Any words by which the app says that a request failed.
 */
const failureWords = /Couldn't|Can't reach|isn't answering|took too long/;

const adminUnder: CurrentSession = {
  ...adminSession,
  underMaintenance: true,
  maintenanceReason: "by-hand",
};

const banner = () => page.getByRole("region", { name: "Maintenance", exact: true });
const updatingBanner = () => page.getByRole("region", { name: "Updating" });
const card = () =>
  page.getByRole("heading", { level: 1, name: "amplop is under maintenance", exact: true });
const button = (name: string) => page.getByRole("button", { name, exact: true });
const row = (n: number) => page.getByRole("row", { name: new RegExp(`Subject ${n},`) });
const stillSignedIn = () => page.getByText(/^You're still signed in/);
const title = (name: string) => page.getByRole("heading", { level: 1, name });

/**
 * serve returns the server of who, with two conversations, one account, and the
 * Security page's reads. Sign out ends the session.
 */
function serve(who: CurrentSession = memberSession): MailApi {
  const api = mailApi([conversation(1), conversation(2)], [listedAccount(1, "ana@example.com")]);
  api.server.session = who;
  api.server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  api.server.on("GET", "/api/v0/sessions", () =>
    data({ sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
  );
  api.server.on("DELETE", "/api/v0/sessions/current", () => {
    api.server.session = undefined;
    return new Response(null, { status: noContent });
  });
  takesMessages(api.server);
  return api;
}

/**
 * open renders the app at address, for a member at work on api.
 */
async function open(address: string, api = serve(), size = fullSize) {
  await page.viewport(size.width, size.height);
  const clock = fakeClock();
  const router = await appRouter(address, api.server);
  await render(<RouterProvider router={router} />);
  await clock.advance(0);
  return { api, clock, router };
}

/**
 * openFresh renders the app at address as a browser that loads it, before it
 * has read anything.
 */
async function openFresh(address: string, api: MailApi) {
  await page.viewport(fullSize.width, fullSize.height);
  const clock = fakeClock();
  api.server.install();
  const router = buildRouter(createMemoryHistory({ initialEntries: [address] }));
  rememberQueryClient(router.options.context.queryClient);
  await render(<RouterProvider router={router} />);
  await clock.advance(0);
  return { clock, router };
}

/**
 * openCard loads the app at address, the Inbox when left out, as a member whom
 * maintenance keeps out, and waits for the card.
 */
async function openCard(address = inbox) {
  const api = serve(keptOutSession);
  api.messages[conversation(1).id] = [message(conversation(1))];
  const { clock, router } = await openFresh(address, api);
  await seconds(clock, 1);
  await expect.element(card()).toBeVisible();
  return { api, clock, router };
}

/**
 * start has maintenance keep api's member out, with nothing told to the tab.
 */
function start(api: MailApi): void {
  api.server.session = keptOutSession;
}

/**
 * end ends maintenance, and lets the tab ask once more.
 */
async function end(api: MailApi, clock: Clock): Promise<void> {
  api.server.session = memberSession;
  await seconds(clock, askMaintenanceMs / 1_000);
}

/**
 * look shows the tab again, as a member does who comes back to it.
 */
function look(): void {
  window.dispatchEvent(new Event("visibilitychange"));
}

/**
 * lookLater shows the tab again once its last read of the session is no longer
 * fresh.
 */
async function lookLater(clock: Clock): Promise<void> {
  await clock.advance(sessionFreshMs);
  look();
  await clock.advance(0);
}

/**
 * startSeen starts maintenance and waits until the tab says so.
 */
async function startSeen(api: MailApi, clock: Clock): Promise<void> {
  start(api);
  await lookLater(clock);
  await expect.element(banner()).toBeVisible();
}

/**
 * signIn fills in the password step and presses Sign in.
 */
async function signIn(): Promise<void> {
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
  await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
  await userEvent.click(button("Sign in"));
}

/**
 * signInToCard signs in, as a member whom maintenance keeps out, at the sign-in
 * that leads to a conversation, and waits for the card.
 */
async function signInToCard() {
  const api = serve();
  api.server.session = undefined;
  api.messages[conversation(1).id] = [message(conversation(1))];
  api.server.on("POST", "/api/v0/sessions", () => {
    api.server.session = keptOutSession;
    return data(complete, created);
  });
  const { clock, router } = await open(conversationPage, api);
  await signIn();
  await seconds(clock, 1);
  await expect.element(card()).toBeVisible();
  return { api, clock, router };
}

/**
 * archive presses Archive on row n. The pointer leaves the row first: over it
 * since the last test, it would not count as coming to it.
 */
async function archive(n: number): Promise<void> {
  await userEvent.unhover(row(n));
  await userEvent.hover(row(n));
  await userEvent.click(row(n).getByRole("button", { name: "Archive" }));
}

describe("an open page as maintenance starts", () => {
  it("keeps a half-written message, and says why it can't be sent", async () => {
    // Given
    const { api } = await open("/compose");
    await typeMessage();
    start(api);

    // When
    await userEvent.click(button("Send"));

    // Then
    const subject = page.getByRole("textbox", { name: "Subject" });
    await expect.element(page.getByText(onHoldDetail)).toBeVisible();
    await expect.element(banner()).toBeVisible();
    await expect.element(subject).toHaveValue("Lunch");
  });

  it("sends a message after the end that was refused before", async () => {
    // Given
    const { api, clock } = await open("/compose");
    await typeMessage();
    start(api);
    await userEvent.click(button("Send"));
    await expect.element(page.getByText(onHoldDetail)).toBeVisible();
    await end(api, clock);
    await expect.element(banner()).not.toBeInTheDocument();

    // When
    await userEvent.click(button("Send"));

    // Then
    await expect
      .element(page.getByRole("region", { name: "Lunch" }).getByText(/^Sent/u))
      .toBeVisible();
  });

  it("says what waits", async () => {
    // Given
    const { api, clock } = await open(inbox);

    // When
    await startSeen(api, clock);

    // Then
    await expect
      .element(banner())
      .toHaveTextContent(
        "amplop is under maintenance, so nothing can be loaded, changed, or sent for now. Keep this tab open, and you can go on from here afterwards.",
      );
    expect(banner().getByRole("link").query()).toBeNull();
  });

  it("lets go once the session is no longer kept out", async () => {
    // Given
    const { api, clock } = await open(inbox);
    await startSeen(api, clock);

    // When
    await end(api, clock);

    // Then
    await expect.element(banner()).not.toBeInTheDocument();
  });

  it("holds its reads, and says no failure", async () => {
    // Given
    const { api, clock } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    await startSeen(api, clock);

    // When its polls come due.
    await seconds(clock, 60);

    // Then
    expect(document.body.innerText).toContain("Subject 2");
    expect(document.body.innerText).not.toMatch(failureWords);
  });

  it("goes on by itself at the end", async () => {
    // Given reads held since its polls came due.
    const { api, clock } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    await startSeen(api, clock);
    await seconds(clock, 60);
    api.conversations.push(conversation(3));

    // When
    await end(api, clock);

    // Then
    await expect.element(row(3)).toBeVisible();
  });

  it("asks at once whether maintenance has ended when a hidden tab shows", async () => {
    // Given
    const { api, clock } = await open(inbox);
    await startSeen(api, clock);
    api.server.session = memberSession;

    // When
    look();
    await clock.advance(0);

    // Then
    await expect.element(banner()).not.toBeInTheDocument();
  });

  it("puts a mail action back, and says why", async () => {
    // Given
    const { api } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    start(api);

    // When
    await archive(2);

    // Then
    await expect.element(page.getByText(onHoldDetail)).toBeVisible();
    await expect.element(row(2)).toBeVisible();
  });

  it("does not send a mail action afterwards that was refused", async () => {
    // Given
    const { api, clock } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    start(api);
    await archive(2);
    await expect.element(page.getByText(onHoldDetail)).toBeVisible();

    // When
    await end(api, clock);
    await seconds(clock, 5);

    // Then
    await expect.element(banner()).not.toBeInTheDocument();
    expect(api.actions).toEqual([]);
  });

  it("holds a page never read, under the banner, never the card", async () => {
    // Given
    const { api, clock, router } = await open(inbox);
    await startSeen(api, clock);

    // When
    void router.navigate({ to: "/settings/security" });
    await seconds(clock, 5);

    // Then
    expect(card().query()).toBeNull();
    await expect.element(banner()).toBeVisible();
    expect(document.body.innerText).not.toMatch(failureWords);
  });

  it("opens a page never read once maintenance ends", async () => {
    // Given
    const { api, clock, router } = await open(inbox);
    await startSeen(api, clock);
    void router.navigate({ to: "/settings/security" });
    await seconds(clock, 5);

    // When
    await end(api, clock);

    // Then
    await expect.element(title("Security")).toBeVisible();
  });

  it("shows one banner, in a compose window over the whole page", async () => {
    // Given
    const { api, clock } = await open("/compose", serve(), phoneSize);
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toBeVisible();

    // When
    await startSeen(api, clock);

    // Then
    await expect
      .element(page.getByRole("dialog").getByRole("region", { name: "Maintenance" }))
      .toBeVisible();
    expect(banner().elements()).toHaveLength(1);
  });

  it("shows an administrator no banner in a compose window over the page, whose link would open behind it", async () => {
    // Given
    await open("/compose", serve(adminUnder));
    await expect.element(banner().getByRole("link")).toBeVisible();

    // When
    await userEvent.click(button("Full screen"));

    // Then
    await expect.element(button("Exit full screen")).toBeVisible();
    expect(
      page.getByRole("dialog").getByRole("region", { name: "Maintenance" }).query(),
    ).toBeNull();
  });

  it("lets the question of Cancel setup be left while a lost answer can't be looked up", async () => {
    // Given a cancel whose answer is lost as maintenance starts.
    const api = totpApi({ ...twoFactorOff, offered: true });
    const clock = fakeClock();
    const router = await appRouter("/settings/security/two-factor", api.server);
    await render(<RouterProvider router={router} />);
    await clock.advance(0);
    await toQr();
    api.server.on("DELETE", "/api/v0/totp/enrollment", () => {
      api.server.session = keptOutSession;
      return lose();
    });
    await userEvent.click(button("Cancel setup"));
    await clock.advance(0);
    await clock.advance(unseenMs);
    const question = page.getByRole("alertdialog", { name: "Cancel setup?" });
    await userEvent.click(question.getByRole("button", { name: "Cancel setup" }));
    await seconds(clock, 60);

    // When
    await userEvent.click(question.getByRole("button", { name: "Keep setting up" }));

    // Then
    await expect.element(question).not.toBeInTheDocument();
  });

  it("shows an update's words alone while amplop updates", async () => {
    // Given
    const { api, clock } = await open(inbox);
    const copy = copyThatUpdates();
    await startSeen(api, clock);

    // When
    copy.state = "updating";
    void getCurrentSession().catch(() => undefined);
    await seconds(clock, 3);

    // Then
    await expect.element(updatingBanner()).toBeVisible();
    await expect.element(banner()).not.toBeInTheDocument();
  });

  it("shows maintenance's words again after an update", async () => {
    // Given
    const { api, clock } = await open(inbox);
    const copy = copyThatUpdates();
    await startSeen(api, clock);
    copy.state = "updating";
    void getCurrentSession().catch(() => undefined);
    await seconds(clock, 3);
    await expect.element(updatingBanner()).toBeVisible();

    // When
    copy.state = "ready";
    await seconds(clock, 1);

    // Then
    await expect.element(banner()).toBeVisible();
    await expect.element(updatingBanner()).not.toBeInTheDocument();
  });

  it("lets go once amplop is ready after an update in which maintenance ended", async () => {
    // Given
    const { api, clock } = await open(inbox);
    const copy = copyThatUpdates();
    await startSeen(api, clock);
    copy.state = "updating";
    void getCurrentSession().catch(() => undefined);
    await seconds(clock, 3);
    await expect.element(updatingBanner()).toBeVisible();

    // When
    api.server.session = memberSession;
    copy.state = "ready";
    await seconds(clock, 1 + askMaintenanceMs / 1_000);

    // Then
    await expect.element(updatingBanner()).not.toBeInTheDocument();
    await expect.element(banner()).not.toBeInTheDocument();
  });
});

/**
 * servePages returns a server that answers what each page below reads as amplop
 * loads.
 */
function servePages(session: CurrentSession = keptOutSession): MailApi {
  const api = serve(session);
  api.server.on("GET", "/api/v0/totp", () => data({ ...twoFactorOff, offered: true }));
  api.messages[conversation(1).id] = [message(conversation(1))];
  return api;
}

describe("amplop loaded while maintenance keeps the member out", () => {
  const pages = [
    { address: inbox, router: "idle", opens: () => row(2) },
    // Its loader waits before the signed-in app can draw.
    {
      address: conversationPage,
      router: "pending",
      opens: () => page.getByRole("heading", { name: "Subject 1" }),
    },
    // The offer goes on to the start page, since its status waits too.
    { address: "/two-factor-setup", router: "idle", opens: () => row(2) },
    // Only an administrator has the restore notice: a member gets the settings.
    {
      address: "/settings/restore-notice",
      router: "pending",
      session: { ...keptOutSession, maintenanceReason: "restore" as const },
      opens: () => title("Security"),
    },
  ];

  it.each(pages)("shows the card on $address", async ({ address, session, router: status }) => {
    // Given
    const api = servePages(session);

    // When
    const { clock, router } = await openFresh(address, api);
    await seconds(clock, 3);
    // The router draws a card of its own until the page has opened.
    await expect.poll(() => router.state.status).toBe(status);

    // Then the card alone, its title where the keyboard starts.
    await expect.element(card()).toHaveFocus();
    await expect
      .element(
        page.getByText(
          "Only administrators can use amplop for now. Keep this tab open, and amplop loads once maintenance ends.",
          { exact: true },
        ),
      )
      .toBeVisible();
    expect(page.getByRole("heading").elements()).toHaveLength(1);
    expect(banner().query()).toBeNull();
    expect(document.title).toBe("amplop is under maintenance - amplop");
  });

  it.each(pages)("opens $address once maintenance ends", async ({ address, session, opens }) => {
    // Given
    const api = servePages(session);
    const { clock } = await openFresh(address, api);
    await seconds(clock, 3);
    await expect.element(card()).toBeVisible();

    // When
    await end(api, clock);

    // Then
    await expect.element(opens()).toBeVisible();
    await expect.element(card()).not.toBeInTheDocument();
  });

  it("opens a page whose loader takes longer than the end, without another wait", async () => {
    // Given a loader that still waits as maintenance ends, so nothing on the
    // page reads the session again.
    const api = serve(keptOutSession);
    api.messages[conversation(1).id] = [message(conversation(1))];
    const { clock } = await openFresh(conversationPage, api);
    await seconds(clock, 1);
    await expect.element(card()).toBeVisible();
    const loaded = held();
    api.server.on("GET", "/api/v0/conversations/{id}", async (_, earlier) => {
      if (!api.server.session?.keptOut) await loaded.promise;
      return earlier();
    });
    await end(api, clock);
    await expect.element(card()).not.toBeInTheDocument();

    // When
    loaded.resolve();

    // Then
    await expect.element(page.getByRole("heading", { name: "Subject 1" })).toBeVisible();
  });

  it("gives way to an update's words", async () => {
    // Given
    const { clock } = await openCard();
    copyThatUpdates("updating");

    // When
    void getCurrentSession().catch(() => undefined);
    await seconds(clock, 3);

    // Then
    await expect.element(title("amplop is starting or updating")).toBeVisible();
    expect(card().query()).toBeNull();
  });

  // The Inbox waits inside the signed-in app, and a conversation before it, for
  // its loader.
  it.each([inbox, conversationPage])(
    "stays on %s while a start is too short to show",
    async (address) => {
      // Given
      const { clock } = await openCard(address);
      copyThatUpdates("updating");

      // When
      void getCurrentSession().catch(() => undefined);
      await seconds(clock, 1);
      await twoFrames();

      // Then
      expect(currentReadiness()).toBe("waiting");
      expect(card().query()).toBeVisible();
    },
  );

  it("comes back after an update", async () => {
    // Given
    const { clock } = await openCard();
    const copy = copyThatUpdates("updating");
    void getCurrentSession().catch(() => undefined);
    await seconds(clock, 3);
    await expect.element(title("amplop is starting or updating")).toBeVisible();

    // When
    copy.state = "ready";
    await seconds(clock, 1);

    // Then
    await expect.element(card()).toHaveFocus();
  });

  it("opens the page after an update in which maintenance ended", async () => {
    // Given
    const { api, clock } = await openCard();
    const copy = copyThatUpdates("updating");
    void getCurrentSession().catch(() => undefined);
    await seconds(clock, 3);
    await expect.element(title("amplop is starting or updating")).toBeVisible();

    // When
    api.server.session = memberSession;
    copy.state = "ready";
    await seconds(clock, 1 + askMaintenanceMs / 1_000);

    // Then
    await expect.element(row(2)).toBeVisible();
    expect(card().query()).toBeNull();
  });

  it("signs out from the card", async () => {
    // Given
    const api = serve(keptOutSession);
    const { clock } = await openFresh(inbox, api);
    await seconds(clock, 1);

    // When
    await userEvent.click(button("Sign out"));
    await seconds(clock, 3);

    // Then
    await expect.element(title("Sign in to amplop")).toBeVisible();
    expect(api.server.session).toBeUndefined();
  });

  it("lets an administrator work who signs in where a member left the card", async () => {
    // Given
    const api = serve(keptOutSession);
    const { clock } = await openFresh(inbox, api);
    await seconds(clock, 1);
    await userEvent.click(button("Sign out"));
    await seconds(clock, 3);
    await expect.element(title("Sign in to amplop")).toBeVisible();
    api.server.on("POST", "/api/v0/sessions", () => {
      api.server.session = adminUnder;
      return data(complete, created);
    });

    // When
    await signIn();

    // Then
    await expect.element(row(2)).toBeVisible();
    expect(banner().element().textContent).toContain("only administrators can use it");
  });

  it("signs out at the next press after a Sign out that failed", async () => {
    // Given
    const api = serve(keptOutSession);
    const { clock } = await openFresh(inbox, api);
    await seconds(clock, 1);
    api.server.once("DELETE", "/api/v0/sessions/current", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );
    await userEvent.click(button("Sign out"));
    await expect.element(stillSignedIn()).toBeVisible();
    await expect.element(card()).toBeVisible();

    // When
    await userEvent.click(button("Sign out"));
    await seconds(clock, 3);

    // Then
    await expect.element(title("Sign in to amplop")).toBeVisible();
  });

  // On the Inbox the router has opened its page, behind the card. A conversation
  // still loads, with no page before it, or with sign-in before it.
  it.each([
    { when: "the Inbox was opened", start: () => openCard(), router: "idle" },
    {
      when: "a conversation was opened",
      start: () => openCard(conversationPage),
      router: "pending",
    },
    { when: "sign-in led to a conversation", start: signInToCard, router: "pending" },
  ])("says once that a Sign out failed, after $when", async (opened) => {
    // Given
    const { api, router } = await opened.start();
    await expect.poll(() => router.state.status).toBe(opened.router);
    api.server.once("DELETE", "/api/v0/sessions/current", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );

    // When
    await userEvent.click(button("Sign out"));

    // Then
    await expect.element(stillSignedIn()).toBeVisible();
    await twoFrames();
    expect(stillSignedIn().elements()).toHaveLength(1);
    expect(card().query()).toBeVisible();
  });

  it("meets a member who finishes the code step after maintenance started", async () => {
    // Given
    const api = serve();
    api.server.session = undefined;
    api.server.on("POST", "/api/v0/sessions", () => data(codeNext, created));
    api.server.on("POST", "/api/v0/sessions/totp", () => {
      api.server.session = keptOutSession;
      return data(complete, created);
    });
    await open("/sign-in", api);
    await signIn();

    // When
    await userEvent.click(page.getByRole("textbox", { name: "Authenticator code" }));
    await userEvent.keyboard("123456{Enter}");

    // Then
    await expect.element(card()).toBeVisible();
  });
});

describe("another administrator's open page", () => {
  it.each([
    { what: "started", before: adminSession, after: adminUnder, banners: 1 },
    { what: "ended", before: adminUnder, after: adminSession, banners: 0 },
  ])("says that maintenance $what when it is looked at again", async (change) => {
    // Given
    const { api, clock } = await open(inbox, serve(change.before));
    await expect.element(row(2)).toBeVisible();
    expect(banner().elements()).toHaveLength(1 - change.banners);
    api.server.session = change.after;

    // When
    await lookLater(clock);

    // Then
    await expect.poll(() => banner().elements()).toHaveLength(change.banners);
  });
});
