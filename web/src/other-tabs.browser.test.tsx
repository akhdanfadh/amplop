import type { ReactElement } from "react";
import { hydrateRoot } from "react-dom/client";
import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { cleanup, render } from "vitest-browser-react";
import { clearAccountData } from "@/api/account-data";
import { usePresence } from "@/api/presence";
import {
  getGetCurrentSessionQueryKey,
  getGetSetupStatusQueryKey,
  getGetSystemEmailQueryKey,
  getListConnectedAccountsQueryKey,
} from "@/api/generated/amplop";
import type {
  CurrentSession,
  ListedSession,
  SignInResult,
  TotpStatus,
  WaitingBackupCodes,
} from "@/api/generated/model";
import { firstLoadHiddenMs } from "@/components/route-states";
import { signInAsked } from "@/features/identity/auth/search";
import { checkingStatus } from "@/features/identity/totp/text";
import {
  off,
  offStatus,
  passwordField,
  toCodes,
  toQr,
} from "@/features/identity/totp/test/helpers";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi, message, type MailApi } from "@/test/mail-api";
import {
  adminSession,
  copyThatUpdates,
  data,
  fakeServer,
  gatewayLogin,
  held,
  keepSilent,
  lose,
  memberSession,
  noCopy,
  problem,
  registrationClosed,
  updatingDetail,
  type Handler,
} from "@/test/server";
import { fakeClock, seconds } from "@/test/clock";
import { tell } from "@/test/tell";
import { fullSize, railSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import { wordsShown } from "@/test/words-shown";

// The tests of what a signed-in page does once another tab of the browser
// changed the session they share (watchOtherTabs), and of what a sign-in
// and a password reset tell the other tabs, through the app's own pages.

const noContent = 204;
const twoFactorOn: TotpStatus = { status: "on", backupCodesLeft: 10, backupCodesWaiting: false };
const twoFactorOff: TotpStatus = { status: "off", backupCodesLeft: 0, backupCodesWaiting: false };
const newCodes: WaitingBackupCodes = {
  // Ten, as the contract asks.
  backupCodes: Array.from({ length: 10 }, (_, n) => `AAAA-BBBB${n}`),
  expiresAt: "2026-11-02T10:15:00Z",
  token: "replace-token",
};
const ben: CurrentSession = { ...memberSession, email: "ben@example.com" };
/**
 * Ana before her address is verified. /verify-email then says who is signed in
 * by where its link leads (expectOnVerifyEmail).
 */
const unverifiedAna: CurrentSession = { ...memberSession, emailVerified: false };
/**
 * An administrator who must set up two-factor authentication first, which
 * opens only the setup card.
 */
const setupSession: CurrentSession = { ...adminSession, totpRequired: true };
/**
 * The browser Ana is signed in with.
 */
const firefox: ListedSession = {
  id: "0193c8a0-0000-7000-8000-000000000001",
  browser: "Firefox",
  os: "Linux",
  signedInAt: "2026-11-01T10:00:00Z",
  signedInFrom: "203.0.113.7",
  lastActiveAt: "2026-11-01T10:00:00Z",
  current: true,
};

let api: MailApi;
/**
 * What the page showed each time the tab opened the start page.
 */
let startPageOpens: string[];

beforeEach(() => {
  api = mailApi([conversation(1)], [listedAccount(1, "ana@example.com")]);
  api.server.on("GET", "/api/v0/totp", () => data(twoFactorOn));
  api.server.on("GET", "/api/v0/sessions", () =>
    data({ sessions: [firefox], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
  );
  api.server.on("POST", "/api/v0/totp/backup-codes", () => data(newCodes));
  startPageOpens = [];
});

/**
 * PresenceShown is a shell that draws only what usePresence says.
 */
function PresenceShown(): ReactElement {
  return <p>{usePresence()}</p>;
}

/**
 * open renders the app at address for the member of session and returns its
 * router.
 */
async function open(address: string, session = memberSession) {
  await page.viewport(fullSize.width, fullSize.height);
  api.server.session = session;
  const router = await appRouter(address, api.server);
  router.options.context.openStartPage = () => startPageOpens.push(document.body.innerText.trim());
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * anotherTab opens another tab of this browser, and returns the news it
 * hears from then on.
 */
function anotherTab(): unknown[] {
  const otherTab = new BroadcastChannel("amplop-account");
  const news: unknown[] = [];
  otherTab.addEventListener("message", (event) => news.push(event.data));
  onTestFinished(() => otherTab.close());
  return news;
}

/**
 * openWithUnsent opens the Inbox with an unsent message in the compose
 * window, and returns the router.
 */
async function openWithUnsent() {
  const router = await open("/compose");
  await userEvent.type(unsent(), "Lunch");
  return router;
}

const emailField = () => page.getByRole("textbox", { name: "Email address" });
/**
 * signedOutNotice finds what sign-in says after a session that ended.
 */
const signedOutNotice = () => page.getByText("You've been signed out. Sign in to continue.");
const unsent = () => page.getByRole("textbox", { name: "Subject" });
/**
 * unsentHidden finds the subject also while nothing on the page shows.
 */
const unsentHidden = () => page.getByRole("textbox", { name: "Subject", includeHidden: true });
/**
 * colorBehind returns element's background, as the browser computes it.
 */
const colorBehind = (element: Element | null) =>
  element && getComputedStyle(element).backgroundColor;
/**
 * fadeOf returns how long element's changes take to show.
 */
const fadeOf = (element: Element) => getComputedStyle(element).transitionDuration;
const banner = () => page.getByText(/^You're signed out, so changes here can't be saved\./);
const codes = () => page.getByRole("list", { name: "Backup codes" });

/**
 * openWithCodes opens the two-factor page on new backup codes not saved yet.
 */
async function openWithCodes() {
  const router = await open("/settings/security/two-factor");
  await userEvent.click(page.getByRole("button", { name: "Replace backup codes" }));
  await userEvent.type(page.getByRole("textbox", { name: "Authenticator code" }), "123456");
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect.element(codes()).toBeVisible();
  return router;
}

/**
 * openSetupCard opens the two-factor setup card, the page of an
 * administrator who must set it up.
 */
async function openSetupCard() {
  api.server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  const router = await open("/two-factor-setup", setupSession);
  await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();
  return router;
}

/**
 * expectOnVerifyEmail waits until /verify-email, the page of an emailed link,
 * opened without one, has read whether a member whose address is not verified
 * yet is signed in: its link leads such a member to Security, and anyone else
 * through sign-in. It leads through sign-in before that read too, so "anyone
 * else" proves a read only after "not verified yet".
 */
async function expectOnVerifyEmail(who: "not verified yet" | "anyone else"): Promise<void> {
  await expect.element(askForLink()).toHaveAttribute("href", askForLinkAddress[who]);
}

const askForLink = () => page.getByRole("link", { name: "Ask for a new link" });
const askForLinkAddress = {
  "not verified yet": "/settings/security",
  "anyone else": "/sign-in?prompt=login&redirect=%2Fsettings%2Fsecurity",
};

/**
 * openPublicAfterMail opens the page of an emailed link, from there Ana's
 * mail, and goes Back.
 */
async function openPublicAfterMail() {
  const router = await open("/verify-email", unverifiedAna);
  await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });
  await expect.element(page.getByText("Subject 1")).toBeVisible();
  router.history.back();
  await expectOnVerifyEmail("not verified yet");
  // The router counts the page as opened a moment after it draws it, and news
  // before then is still the signed-in page's.
  await expect.poll(() => router.state.resolvedLocation?.pathname).toBe("/verify-email");
  return router;
}

const sidebarLink = (name: string) => page.getByRole("link", { name, exact: true });
/**
 * coveredTitle finds the title of the page called name also under the cover.
 */
const coveredTitle = (name: string) =>
  page.getByRole("heading", { level: 1, name, includeHidden: true });

const signOutButton = () => page.getByRole("button", { name: "Sign out of this browser" });

const isPageShown = () => document.body.checkVisibility({ visibilityProperty: true });

/**
 * coverPage covers the page, as another tab's news does until the server has
 * answered whose session it is, which has taken focus from the page. It
 * returns a function that lets the server name the member of session and
 * returns once the page shows again.
 */
async function coverPage(session = memberSession): Promise<() => Promise<void>> {
  const answered = held();
  api.server.on("GET", "/api/v0/sessions/current", async () => {
    await answered.promise;
    return data(session);
  });
  await tell("changed");
  await expect.poll(isPageShown).toBe(false);
  await twoFrames();
  return async () => {
    answered.resolve();
    await expect.poll(isPageShown).toBe(true);
    await twoFrames();
  };
}

const conversationAddress = `/mail/inbox/${conversation(1).id}`;

/**
 * messageId returns the ID of the nth message of a long conversation.
 */
const messageId = (n: number) => `00000000-0000-4000-8000-0000000009${String(n).padStart(2, "0")}`;

/**
 * goToRow puts focus on the row of that conversation in the Inbox.
 */
async function goToRow(): Promise<void> {
  const row = page.getByRole("row", { name: /Subject 1/ });
  await expect.element(row).toBeVisible();
  row.element().focus();
}

/**
 * goNowhere takes focus from Security, so the cover's "Loading..." takes it.
 */
async function goNowhere(): Promise<void> {
  await expect.element(coveredTitle("Security")).toHaveFocus();
  if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
}

/**
 * openUnderCover opens address and runs start there, then covers the page and
 * opens the conversation at conversationAddress under the cover, or at the
 * message whose ID is at. It returns the router, the conversation's
 * title, and a function that uncovers the page again.
 */
async function openUnderCover(address: string, start: () => Promise<void>, at?: string) {
  // Focus starts elsewhere before any press.
  await userEvent.keyboard("{ArrowDown}");
  const router = await open(address);
  await start();
  const uncover = await coverPage();
  await router.navigate({ to: conversationAddress, search: { message: at } });
  const title = page.getByRole("heading", { level: 2, name: "Subject 1", includeHidden: true });
  await expect.element(title).toBeInTheDocument();
  return { router, title, uncover };
}

/**
 * openSecurity opens the settings on Security as an administrator, whose
 * sidebar has Members and Registration too, and returns the router.
 */
async function openSecurity() {
  const router = await open("/settings/security", adminSession);
  await expect.element(coveredTitle("Security")).toBeVisible();
  return router;
}

/**
 * pickUnderCover runs pick, which opens Registration, by keyboard in the
 * settings' sidebar by default, and meanwhile while that page still loads.
 * Then it covers the page and lets Registration come under the cover. It
 * returns a function that uncovers the page again.
 */
async function pickUnderCover({
  pick = async () => {
    sidebarLink("Registration").element().focus();
    await userEvent.keyboard("{Enter}");
  },
  meanwhile = () => undefined,
}: {
  pick?: () => void | Promise<void>;
  meanwhile?: () => void;
} = {}): Promise<() => Promise<void>> {
  const read = held();
  api.server.on("GET", "/api/v0/registration/settings", async () => {
    await read.promise;
    return data(registrationClosed);
  });
  await pick();
  meanwhile();
  const uncover = await coverPage(adminSession);
  read.resolve();
  await expect.element(coveredTitle("Registration")).toBeInTheDocument();
  return uncover;
}

describe("a page whose session another tab changed", () => {
  it("is gone before the start page opens once another member signed in there", async () => {
    // Given new backup codes on the page.
    await openWithCodes();

    // When Ben signs in. The server says so once, and any other read of the
    // session hangs, so the page must go on that one answer.
    api.server.session = ben;
    api.server.on("GET", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));
    api.server.once("GET", "/api/v0/sessions/current", () => data(ben));
    await tell("changed");

    // Then nothing was on screen as the start page opened.
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it("draws the shell as it was built when the news came before its first render, then follows the news", async () => {
    // Given the shell, built in Node while a tab is "here", and a tab whose
    // member signed out elsewhere before React took the shell over.
    const shell = document.createElement("div");
    shell.innerHTML = "<p>here</p>";
    document.body.append(shell);
    onTestFinished(() => shell.remove());
    await open("/mail/inbox");
    await tell("signed-out");
    await expect.poll(() => startPageOpens.length).toBe(1);

    // When
    const failures: unknown[] = [];
    const root = hydrateRoot(shell, <PresenceShown />, {
      onRecoverableError: (err) => failures.push(err),
    });
    onTestFinished(() => root.unmount());

    // Then
    await expect.poll(() => shell.textContent).toBe("gone");
    expect(failures).toEqual([]);
  });

  it("is gone too on the two-factor setup card", async () => {
    // Given
    await openSetupCard();

    // When
    api.server.session = ben;
    await tell("changed");

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it("is gone with its unsent message once the member signed out there", async () => {
    // Given
    await openWithUnsent();

    // When
    api.signedOut = true;
    await tell("signed-out");

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it("is gone too while it leaves for a page anyone may open", async () => {
    // Given Ana's page still on screen while sign-in's guard waits for the
    // session.
    const router = await openWithUnsent();
    const asked = held();
    api.server.on("GET", "/api/v0/sessions/current", () => {
      asked.resolve();
      return new Promise<Response>(() => {});
    });
    await router.options.context.queryClient.invalidateQueries({
      queryKey: getGetCurrentSessionQueryKey(),
      refetchType: "none",
    });
    void router.navigate({ to: "/sign-in", ignoreBlocker: true });
    await asked.promise;

    // When
    await tell("signed-out");

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it("leaves none of what the tab kept for its member to the next one", async () => {
    // Given a value the browser keeps for the next document.
    await open("/mail/inbox");
    sessionStorage.setItem("amplop-test", "Ana's");

    // When
    await tell("signed-out");

    // Then it is gone as the start page opens.
    await expect.poll(() => startPageOpens).toEqual([""]);
    expect(sessionStorage.getItem("amplop-test")).toBeNull();
  });

  it.each([
    { place: "in the member menu", address: "/mail/inbox", session: memberSession, menu: true },
    {
      place: "on Security",
      address: "/settings/security",
      session: memberSession,
      name: "Sign out of this browser",
    },
    {
      place: "on the two-factor setup card",
      address: "/two-factor-setup",
      session: setupSession,
      name: "Not now? Sign out",
    },
  ])("hears of a Sign out $place", async ({ address, session, menu, name = "Sign out" }) => {
    // Given another tab.
    const news = anotherTab();
    api.server.on("DELETE", "/api/v0/sessions/current", () => new Response(null, { status: 204 }));
    await open(address, session);
    if (menu) await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));

    // When
    await userEvent.click(page.getByRole("button", { name, exact: true }));

    // Then
    await expect.poll(() => news).toEqual(["signed-out"]);
  });

  it("is gone when the answer does not say who is signed in", async () => {
    // Given
    await openWithUnsent();

    // When
    api.server.on("GET", "/api/v0/sessions/current", () => data({}));
    await tell("changed");

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it("is gone once its own read of the session names another member, with no news", async () => {
    // Given
    const router = await openWithCodes();

    // When
    api.server.session = ben;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it("is covered while the server is asked, then back with its focus for the same member", async () => {
    // Given an answer on its way.
    await openWithUnsent();
    const answered = held();
    api.server.on("GET", "/api/v0/sessions/current", async () => {
      await answered.promise;
      return data(memberSession);
    });

    // When
    await tell("changed");

    // Then
    await expect.element(unsentHidden()).not.toBeVisible();
    await expect.element(page.getByText("Loading...")).toBeVisible();
    answered.resolve();
    await expect.element(unsent()).toBeVisible();
    await expect.element(unsent()).toHaveValue("Lunch");
    await expect.element(unsent()).toHaveFocus();
  });

  it("hides all of it under the cover, the narrow sidebar's divider too", async () => {
    // Given the narrow sidebar, whose divider shows in place of the word
    // "Accounts" and sets its own visibility.
    await open("/mail/inbox");
    await page.viewport(railSize.width, railSize.height);
    const divider = page.getByText("Accounts", { exact: true }).element().getBoundingClientRect();
    api.server.on("GET", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));

    // When
    await tell("changed");

    // Then the cover lies on top there, in the page's own colour, and shows
    // after as long as a first load's "Loading..." (firstLoadHiddenMs).
    const loading = page.getByText("Loading...");
    await expect.element(loading).toBeVisible();
    // Around the loading view, which is around its words.
    const cover = loading.element().parentElement?.parentElement ?? null;
    const top = document.elementFromPoint(
      divider.x + divider.width / 2,
      divider.y + divider.height / 2,
    );
    expect(cover?.contains(top)).toBe(true);
    expect(colorBehind(cover)).toBe(colorBehind(document.body));
    expect(cover?.getAnimations()[0]?.effect?.getTiming().delay).toBe(firstLoadHiddenMs);
  });

  it("comes back scrolled as it was", async () => {
    // Given Security scrolled to its top, with focus on its last button.
    await open("/settings/security");
    await page.viewport(fullSize.width, 300);
    const button = page.getByRole("button", { name: "Sign out of this browser" });
    button.element().focus();
    page.getByRole("main").element().scrollIntoView();
    await expect.element(button).not.toBeInViewport();
    const answered = held();
    api.server.on("GET", "/api/v0/sessions/current", async () => {
      await answered.promise;
      return data(memberSession);
    });

    // When it is covered, which takes the button's focus, and comes back.
    await tell("changed");
    await expect.poll(() => document.activeElement).toBe(document.body);
    answered.resolve();

    // Then
    await expect.element(button).toHaveFocus();
    await expect.element(button).not.toBeInViewport();
  });

  it("asks again, still covered, until amplop can be reached", async () => {
    // Given
    const clock = fakeClock();
    await openWithUnsent();
    let asked = 0;
    api.server.on("GET", "/api/v0/sessions/current", () => {
      asked += 1;
      if (asked === 1) return problem(429);
      if (asked === 2) return problem(500);
      if (asked === 3) return gatewayLogin();
      return asked < 6 ? lose() : data(memberSession);
    });

    // When
    await tell("changed");

    // Then
    for (const times of [1, 2, 3, 4, 5]) {
      // oxlint-disable-next-line eslint/no-await-in-loop -- one ask after another.
      await expect.poll(() => asked).toBe(times);
      // oxlint-disable-next-line eslint/no-await-in-loop -- as above.
      await expect.element(unsentHidden()).not.toBeVisible();
      // oxlint-disable-next-line eslint/no-await-in-loop -- as above.
      await expect.element(page.getByText(/^Can't reach amplop to check/)).toBeVisible();
      // oxlint-disable-next-line eslint/no-await-in-loop -- as above.
      await clock.advance(2_000);
    }
    await expect.element(unsent()).toBeVisible();
    await expect.element(unsent()).toHaveValue("Lunch");
    expect(startPageOpens).toEqual([]);
  });

  it("asks once at a time while amplop can't be reached, however often the session changed", async () => {
    // Given two changes, neither answered.
    const clock = fakeClock();
    await openWithUnsent();
    let asked = 0;
    api.server.on("GET", "/api/v0/sessions/current", () => {
      asked += 1;
      return lose();
    });
    const unreached = page.getByText(/^Can't reach amplop to check/);
    await tell("changed");
    await expect.element(unreached).toBeVisible();
    await tell("changed");
    await expect.poll(() => asked).toBe(2);
    await expect.element(unreached).toBeVisible();

    // When it is time to ask again.
    await clock.advance(2_000);

    // Then only the later change's ask goes out.
    expect(asked).toBe(3);
  });

  it("says that amplop can't be reached while the browser is offline", async () => {
    // Given
    await openWithUnsent();
    onlineManager.setOnline(false);
    api.server.on("GET", "/api/v0/sessions/current", () => lose());

    // When
    await tell("changed");

    // Then
    await expect
      .element(page.getByRole("alert").filter({ hasText: /^Can't reach amplop to check/ }))
      .toBeVisible();
    await expect.element(unsentHidden()).not.toBeVisible();
  });

  it.each([
    { asks: "as long as the server asks", retryAfter: 30, waits: 30_000 },
    // More than a browser's timer holds, which then runs at once.
    { asks: "a minute when the server asks for longer", retryAfter: 3_000_000, waits: 60_000 },
  ])("waits $asks before it asks again", async ({ retryAfter, waits }) => {
    // Given a busy server that says when to come back.
    const clock = fakeClock();
    await openWithUnsent();
    let asked = 0;
    api.server.on("GET", "/api/v0/sessions/current", () => {
      asked += 1;
      return problem(503, "/api/v0/problems/service-busy", { retryAfter });
    });
    await tell("changed");
    await expect.element(page.getByText(/^Can't reach amplop to check/)).toBeVisible();

    // When that time is almost up.
    await clock.advance(waits - 1_000);

    // Then nothing was asked yet, and then it is.
    expect(asked).toBe(1);
    await clock.advance(1_000);
    await expect.poll(() => asked).toBe(2);
  });

  it("stays gone, whatever comes before the start page has opened", async () => {
    // Given a page that is gone, whose start page is slow to open.
    await openWithCodes();
    api.signedOut = true;
    await tell("signed-out");
    await expect.poll(() => startPageOpens).toEqual([""]);

    // When Ben signs in before it lands.
    api.signedOut = false;
    api.server.session = ben;
    await tell("changed");

    // Then
    expect(document.body.textContent.trim()).toBe("");
    expect(startPageOpens).toEqual([""]);
  });

  it("stays gone when its own Sign out is answered", async () => {
    // Given a Sign out on its way, and another tab's that was faster.
    const router = await openSecurity();
    const answered = held();
    api.server.on("DELETE", "/api/v0/sessions/current", async () => {
      await answered.promise;
      return new Response(null, { status: noContent });
    });
    await userEvent.click(signOutButton());
    api.signedOut = true;
    await tell("signed-out");
    await expect.poll(() => startPageOpens).toEqual([""]);

    // When
    answered.resolve();
    await twoFrames();

    // Then
    expect(document.body.textContent.trim()).toBe("");
    expect(router.latestLocation.pathname).toBe("/settings/security");
  });

  it("does not come back after its own Sign out when another tab signs in while sign-in opens", async () => {
    // Given
    const router = await openSecurity();
    // The guard asks nothing after a Sign out, so no answer of the server's can
    // hold sign-in back.
    const opens = held();
    vi.spyOn(router.routesById["/_auth/sign-in"].options, "beforeLoad").mockImplementation(
      () => opens.promise,
    );
    api.server.on(
      "DELETE",
      "/api/v0/sessions/current",
      () => new Response(null, { status: noContent }),
    );
    await userEvent.click(signOutButton());
    await expect.element(coveredTitle("Security")).not.toBeInTheDocument();

    // When
    await tell("changed");
    await twoFrames();

    // Then
    expect(coveredTitle("Security").query()).toBeNull();
    opens.resolve();
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
  });

  it("opens sign-in, which says why, when the session ended with nothing held", async () => {
    // Given
    await open("/settings/security");
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();

    // When
    api.signedOut = true;
    await tell("changed");

    // Then
    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(startPageOpens).toEqual([]);
  });

  it("does not come back from under the cover when nobody is signed in", async () => {
    // Given a page covered while the server is asked, whose answer to
    // sign-in's own look then takes longer.
    await open("/settings/security");
    await expect.element(coveredTitle("Security")).toBeVisible();
    const asked = keepSilent("/api/v0/sessions/current");
    api.signedOut = true;
    await tell("changed");
    await expect.poll(isPageShown).toBe(false);
    const looked = keepSilent("/api/v0/sessions/current");
    const words = wordsShown();

    // When
    asked.resolve();

    // Then
    await expect.element(coveredTitle("Security")).not.toBeInTheDocument();
    looked.resolve();
    await expect.element(signedOutNotice()).toBeVisible();
    expect(words.filter((shown) => !/^$|^Loading\.\.\.$|Sign in to amplop/.test(shown))).toEqual(
      [],
    );
  });

  it("shows the page anyone may open that Back leads to from under the cover, once its own read names another member", async () => {
    // Given Security covered while the server is asked, and Back.
    const router = await open("/verify-email", unverifiedAna);
    await router.navigate({ to: "/settings/security" });
    await expect.element(coveredTitle("Security")).toBeVisible();
    const asked = held();
    api.server.once("GET", "/api/v0/sessions/current", async () => {
      await asked.promise;
      return data(ben);
    });
    await tell("changed");
    await expect.poll(isPageShown).toBe(false);
    router.history.back();
    await expect.poll(() => router.state.resolvedLocation?.pathname).toBe("/verify-email");

    // When
    api.server.session = ben;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });

    // Then
    await expect.poll(isPageShown).toBe(true);
    await expectOnVerifyEmail("anyone else");
    expect(startPageOpens).toEqual([]);
    asked.resolve();
  });

  it("covers an open dialog at once, and gives its focus back", async () => {
    // Given the question before a message is discarded.
    await openWithUnsent();
    await userEvent.click(page.getByRole("button", { name: "Discard" }));
    const keep = page.getByRole("alertdialog").getByRole("button", { name: "Keep editing" });
    await expect.element(keep).toHaveFocus();
    await expect
      .poll(() => document.querySelector("[data-entering]"), { message: "the dialog is in" })
      .toBeNull();
    const answered = held();
    api.server.on("GET", "/api/v0/sessions/current", async () => {
      await answered.promise;
      return data(memberSession);
    });
    const button = keep.element();
    const fade = fadeOf(button);

    // When
    await tell("changed");

    // Then it is hidden with the page, with no transition of its own, which
    // it has again once it is back.
    await expect
      .poll(() => document.body.checkVisibility({ visibilityProperty: true }))
      .toBe(false);
    expect(button.checkVisibility({ visibilityProperty: true })).toBe(false);
    answered.resolve();
    await expect.element(keep).toHaveFocus();
    expect(fadeOf(button)).toBe(fade);
  });

  it.each([
    {
      cover: "that came while nothing had focus",
      before: () => Promise.resolve(unsent().element().blur()),
    },
    {
      // The other tab then changes the session again.
      cover: "whose first ask was lost",
      before: async () => {
        api.server.once("GET", "/api/v0/sessions/current", () => lose());
        await tell("changed");
        await expect.element(page.getByText(/^Can't reach amplop to check/)).toBeVisible();
      },
    },
  ])(
    "gives focus back to Compose as the window closes, after a cover $cover",
    async ({ before }) => {
      // Given a message opened with Compose, and the page covered, then back.
      await open("/mail/inbox");
      const compose = page.getByRole("button", { name: "Compose", exact: true });
      await userEvent.click(compose);
      await userEvent.click(unsent());
      const answered = held();
      api.server.on("GET", "/api/v0/sessions/current", async () => {
        await answered.promise;
        return data(memberSession);
      });
      await before();
      await tell("changed");
      const loading = page.getByRole("status").filter({ hasText: "Loading..." });
      await expect.element(loading).toHaveFocus();
      answered.resolve();
      await expect.element(unsent()).toBeVisible();

      // When
      await userEvent.click(page.getByRole("button", { name: "Close" }));

      // Then
      await expect.element(unsent()).not.toBeInTheDocument();
      await expect.element(compose).toHaveFocus();
    },
  );

  it("is gone once opened again from a page anyone may open that heard the news", async () => {
    // Given Ana's mail in memory, and Ben signed in since. The page reads the
    // session again at the news; read before the mail opens, it would only
    // clear what is Ana's (the test below).
    const router = await openPublicAfterMail();
    const answered = held();
    api.server.on("GET", "/api/v0/sessions/current", async () => {
      await answered.promise;
      return data(ben);
    });
    await tell("changed");

    // When
    const opened = router.navigate({ to: "/mail/$place", params: { place: "inbox" } });
    answered.resolve();
    await opened;

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it.each([
    {
      while: "amplop updates",
      stop: () => {
        const copy = copyThatUpdates("updating");
        return () => {
          copy.state = "ready";
        };
      },
      says: "amplop is starting or updating",
    },
    {
      while: "the browser is offline",
      stop: () => {
        const { server } = api;
        const session = "/api/v0/sessions/current";
        server.on("GET", session, () => lose());
        onlineManager.setOnline(false);
        onTestFinished(() => onlineManager.setOnline(true));
        return () => {
          server.on("GET", session, () => data(ben));
          onlineManager.setOnline(true);
        };
      },
      says: "Loading...",
    },
  ])(
    "shows none of the first member's mail to the next one who opens it while $while",
    async ({ stop, says }) => {
      // Given Ana's mail in memory, and Ben signed in since, of whom the page's
      // own read, also once it has given up, has not heard.
      const clock = fakeClock();
      await openPublicAfterMail();
      api.server.session = ben;
      const goOn = stop();
      await tell("changed");
      await seconds(clock, 4);

      // When
      await userEvent.click(page.getByRole("link", { name: "amplop" }));
      await seconds(clock, 1);

      // Then the app waits for whose session it is, and starts over.
      await expect.element(page.getByText(says, { exact: true })).toBeVisible();
      await expect.element(page.getByText("Subject 1")).not.toBeInTheDocument();
      goOn();
      await seconds(clock, 2);
      await expect.poll(() => startPageOpens).toEqual([""]);
    },
  );

  it("shows none of the first member's mail to the next one after Try again on a page that could not load", async () => {
    // Given Ana's mail in memory, Ben signed in since, and an app that could
    // not open, since no read of the session is answered.
    const clock = fakeClock();
    await openPublicAfterMail();
    api.server.on("GET", "/api/v0/sessions/current", () => noCopy());
    await tell("changed");
    await seconds(clock, 5);
    await userEvent.click(page.getByRole("link", { name: "amplop" }));
    await seconds(clock, 5);
    const again = page.getByRole("button", { name: "Try again" });

    // When
    await userEvent.click(again);
    await seconds(clock, 5);

    // Then it still can't, and starts over once it hears of Ben.
    await expect.element(page.getByText("Subject 1")).not.toBeInTheDocument();
    await expect.element(again).toBeVisible();
    api.server.on("GET", "/api/v0/sessions/current", () => data(ben));
    await userEvent.click(again);
    await seconds(clock, 5);
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it.each([
    {
      how: "the first one signed out",
      change: async () => {
        api.server.session = undefined;
        await tell("signed-out");
        await expectOnVerifyEmail("anyone else");
        api.server.session = ben;
      },
    },
    {
      how: "a public page read the session",
      change: async (client: QueryClient) => {
        api.server.session = ben;
        await client.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });
      },
    },
  ])("shows another member none of the first one's mail once $how", async ({ change }) => {
    // Given Ana's mail in memory, and Ben's that does not come.
    const router = await openPublicAfterMail();
    api.server.on("GET", "/api/v0/conversations", () => problem(503));

    // When
    await change(router.options.context.queryClient);
    await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });

    // Then
    await expect.element(page.getByRole("button", { name: ben.email })).toBeVisible();
    await expect.element(page.getByText("Subject 1")).not.toBeInTheDocument();
    expect(startPageOpens).toEqual([]);
  });

  it.each([
    {
      address: "/verify-email",
      session: unverifiedAna,
      read: "/api/v0/sessions/current",
      shown: askForLink,
      leadsTo: askForLinkAddress["anyone else"],
    },
    {
      address: "/register",
      session: undefined,
      read: "/api/v0/registration",
      shown: () => page.getByRole("heading", { level: 1, name: "Registration is closed" }),
      leadsTo: null,
    },
  ] as const)(
    "goes on at $address when a member signs out there before its read is answered",
    async ({ address, session, read, shown, leadsTo }) => {
      // Given
      api.server.session = session;
      const asked = held();
      const answered = held();
      api.server.once("GET", read, async (_, earlier) => {
        // The answer as of now, which comes only after the news.
        const answer = earlier();
        asked.resolve();
        await answered.promise;
        return answer;
      });
      const router = await appRouter(address, api.server);
      await render(<RouterProvider router={router} />);
      await asked.promise;

      // When
      api.server.session = undefined;
      await tell("signed-out");
      answered.resolve();

      // Then once every read is answered: /verify-email leads anyone else than
      // Ana through sign-in from the start.
      await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
      await expect.element(shown()).toBeVisible();
      expect(shown().element().getAttribute("href")).toBe(leadsTo);
    },
  );

  // The second address has a way back as sign-in's can, and only sign-in goes
  // elsewhere to drop it.
  it.each(["/register", "/register?redirect=%2Fmail%2Finbox"])(
    "keeps what a visitor typed on %s when a member signs out there",
    async (address) => {
      // Given
      api.server.session = undefined;
      api.server.on("GET", "/api/v0/registration", () => data({ open: true }));
      const router = await appRouter(address, api.server);
      await render(<RouterProvider router={router} />);
      await userEvent.fill(emailField(), "cy@example.com");

      // When
      await tell("signed-out");

      // Then also once whatever the page asked again is answered.
      const { queryClient } = router.options.context;
      await expect.poll(() => queryClient.isFetching() + Number(router.state.isLoading)).toBe(0);
      await expect.element(emailField()).toHaveValue("cy@example.com");
      await expect.element(emailField()).toHaveFocus();
    },
  );

  it("forgets on sign-in where the member was once they sign out there", async () => {
    // Given Ana's search, whose 401 came before the news, and an address
    // typed on sign-in since.
    const router = await open("/mail/search?q=divorce%20lawyer");
    await expect.element(page.getByRole("heading", { name: "Search results" })).toBeVisible();
    api.server.session = undefined;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });
    await expect.element(signedOutNotice()).toBeVisible();
    expect(router.state.location.href).toContain("lawyer");
    await userEvent.fill(emailField(), "ben@example.com");

    // When
    await tell("signed-out");

    // Then
    await expect.poll(() => router.state.location.href).toBe("/sign-in");
    // In place of the way back, so Back does not lead there.
    expect(router.history.length).toBe(1);
    await expect.element(signedOutNotice()).not.toBeInTheDocument();
    await expect.element(emailField()).toHaveValue("ben@example.com");
  });

  it("forgets it also while sign-in is still opening", async () => {
    // Given a tab opened on Ana's search, whose guard got a 401 and whose
    // sign-in still asks for the session itself.
    const asked = held();
    const answered = held();
    let reads = 0;
    api.server.on("GET", "/api/v0/sessions/current", async () => {
      reads += 1;
      if (reads > 1) {
        asked.resolve();
        await answered.promise;
      }
      return problem(401, "/api/v0/problems/unauthenticated");
    });
    const opening = appRouter("/mail/search?q=divorce%20lawyer", api.server);
    await asked.promise;

    // When
    await tell("signed-out");
    answered.resolve();

    // Then
    const router = await opening;
    await expect.poll(() => router.state.resolvedLocation?.href).toBe("/sign-in");
  });

  it("holds nothing of a member's mail on a page anyone may open once they sign out there", async () => {
    // Given
    const router = await openPublicAfterMail();
    const { queryClient } = router.options.context;

    // When
    api.server.session = undefined;
    await tell("signed-out");

    // Then only what the page and the setup check read themselves is left.
    await expect.poll(() => queryClient.isFetching()).toBe(0);
    expect(
      queryClient
        .getQueryCache()
        .getAll()
        .filter((query) => query.state.data !== undefined)
        .map((query) => query.queryKey),
    ).toEqual([getGetSetupStatusQueryKey()]);
  });

  it("leads on from a page anyone may open as fits who is signed in, each time that changes there", async () => {
    // Given
    await open("/verify-email", unverifiedAna);
    await expectOnVerifyEmail("not verified yet");
    api.server.session = undefined;
    await tell("changed");
    await expectOnVerifyEmail("anyone else");

    // When
    api.server.session = { ...ben, emailVerified: false };
    await tell("changed");

    // Then
    await expectOnVerifyEmail("not verified yet");
  });

  it.each([
    { signedIn: "the same member", session: memberSession },
    { signedIn: "another member", session: ben },
  ])(
    "opens the mail of $signedIn once they sign in there while sign-in opens",
    async ({ session }) => {
      // Given sign-in opening in a tab whose browser is signed in by now.
      api = mailApi([conversation(1)], [listedAccount(1, "mail@example.com")]);
      const older = answerOnce(memberSession);
      const opening = open("/sign-in");
      await older.asked;

      // When
      api.server.session = session;
      await tell("changed");
      older.resolve();

      // Then
      await opening;
      await expect.element(memberButton(session)).toBeVisible();
      expect(startPageOpens).toEqual([]);
    },
  );

  it("opens the mail of another member who signed in there while a page anyone may open asked who is signed in", async () => {
    // Given the page of an emailed link, open, and its answer on its way.
    api = mailApi([conversation(1)], [listedAccount(1, "mail@example.com")]);
    const older = answerOnce(memberSession);
    const router = await open("/verify-email");
    await older.asked;
    await expect.poll(() => router.state.isLoading).toBe(false);
    api.server.session = { ...ben, emailVerified: false };
    await tell("changed");
    older.resolve();
    await expectOnVerifyEmail("not verified yet");
    const words = wordsShown();

    // When
    await userEvent.click(page.getByRole("link", { name: "amplop" }));

    // Then
    await expect.element(memberButton(ben)).toBeVisible();
    expect(words.filter((seen) => seen.includes(memberSession.email))).toEqual([]);
  });

  it("opens the mail of another member who signed in there once sign-in, left while it asked, opens again", async () => {
    // Given sign-in's guard asking, and Back at a page that asks nothing.
    api = mailApi([conversation(1)], [listedAccount(1, "mail@example.com")]);
    const router = await open("/reset-password");
    const older = answerOnce(memberSession);
    void router.navigate({ to: "/sign-in" });
    await older.asked;
    await router.navigate({ to: "/reset-password" });
    await expect.poll(() => router.state.isLoading).toBe(false);
    api.server.session = ben;
    await tell("changed");
    older.resolve();
    await twoFrames();
    const words = wordsShown();

    // When
    await router.navigate({ to: "/sign-in" });

    // Then
    await expect.element(memberButton(ben)).toBeVisible();
    expect(words.filter((seen) => seen.includes(memberSession.email))).toEqual([]);
  });

  it("keeps where a page anyone may open leads until the server says who is signed in", async () => {
    // Given
    await open("/verify-email", unverifiedAna);
    await expectOnVerifyEmail("not verified yet");
    const newer = answerOnce(ben);

    // When
    await tell("changed");
    await newer.asked;
    await twoFrames();

    // Then
    expect(askForLink().element().getAttribute("href")).toBe(askForLinkAddress["not verified yet"]);
  });

  it("asks once when a public page's own read names another member", async () => {
    // Given
    const router = await open("/verify-email", unverifiedAna);
    const { queryClient } = router.options.context;
    await expectOnVerifyEmail("not verified yet");
    const asks = () =>
      api.server.requests.filter((asked) => asked.path === "/api/v0/sessions/current").length;
    const before = asks();

    // When
    api.server.session = ben;
    await queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });

    // Then
    await expectOnVerifyEmail("anyone else");
    await expect.poll(() => queryClient.isFetching()).toBe(0);
    expect(asks() - before).toBe(1);
  });

  it("offers no account on sign-in after an administrator closed registration and signed out", async () => {
    // Given sign-in, which offered one, and then the administrator's Inbox.
    api.server.session = undefined;
    api.server.on("GET", "/api/v0/registration", () => data({ open: true }));
    const router = await appRouter("/sign-in", api.server);
    await render(<RouterProvider router={router} />);
    const create = page.getByRole("link", { name: "Create an account" });
    await expect.element(create).toBeVisible();
    api.server.session = adminSession;
    clearAccountData(router.options.context.queryClient);
    await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });
    await expect.element(page.getByText("Subject 1")).toBeVisible();

    // When registration closes, and the read that says so gets no answer.
    api.server.on("DELETE", "/api/v0/sessions/current", () => {
      api.server.session = undefined;
      return new Response(null, { status: 204 });
    });
    api.server.on("GET", "/api/v0/registration", () => new Promise<Response>(() => {}));
    await userEvent.click(page.getByRole("button", { name: adminSession.email }));
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    await expect.element(create).not.toBeInTheDocument();
  });

  it("keeps the notice of a new account on sign-in when a member signs out there", async () => {
    // Given sign-in as it opens once an account is created.
    api.server.session = undefined;
    const router = await appRouter("/sign-in", api.server);
    await router.navigate({ to: "/sign-in", state: { registeredEmail: "cy@example.com" } });
    await render(<RouterProvider router={router} />);
    await expect.element(emailField()).toHaveValue("cy@example.com");

    // When
    await tell("signed-out");

    // Then
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    await expect.poll(() => router.state.isLoading).toBe(false);
    await expect.element(page.getByText(/Your account is created\./)).toBeVisible();
    await expect.element(emailField()).toHaveValue("cy@example.com");
  });

  it("keeps a form opened by a press, with its notice and address, when the member signs out there", async () => {
    // Given the form as a finished link opens it, over Ana's session.
    api.server.session = memberSession;
    const router = await appRouter("/verify-email", api.server);
    await router.navigate({ ...signInAsked, state: { passwordResetEmail: "cy@example.com" } });
    await render(<RouterProvider router={router} />);
    await expect.element(emailField()).toHaveValue("cy@example.com");

    // When
    api.server.session = undefined;
    await tell("signed-out");

    // Then
    const { queryClient } = router.options.context;
    await expect.poll(() => queryClient.isFetching() + Number(router.state.isLoading)).toBe(0);
    await expect.element(page.getByText(/Your password is changed\./)).toBeVisible();
    await expect.element(emailField()).toHaveValue("cy@example.com");
  });

  it("goes on at the code of another member's sign-in when the member signs out there", async () => {
    // Given Ben at the code step, over Ana's session.
    api.server.session = memberSession;
    const codeNext: SignInResult = { step: "totp" };
    api.server.on("POST", "/api/v0/sessions", () => data(codeNext, created));
    api.server.on("POST", "/api/v0/sessions/totp", () => {
      api.server.session = ben;
      const signedIn: SignInResult = { step: "complete" };
      return data(signedIn, created);
    });
    const router = await appRouter("/sign-in?prompt=login", api.server);
    await render(<RouterProvider router={router} />);
    await sendStep("password");
    const code = page.getByRole("textbox", { name: "Authenticator code" });
    await expect.element(code).toBeVisible();

    // When
    api.server.session = undefined;
    await tell("signed-out");
    const { queryClient } = router.options.context;
    await expect.poll(() => queryClient.isFetching() + Number(router.state.isLoading)).toBe(0);

    // Then the step is there, and works: its code signs Ben in.
    await expect.element(code).toBeVisible();
    await sendStep("code");
    await expect.element(page.getByRole("button", { name: ben.email })).toBeVisible();
  });

  it("opens plain sign-in in place of a pressed one that has a way back once a member signs out there", async () => {
    // Given
    api.server.session = memberSession;
    const router = await appRouter(
      "/sign-in?prompt=login&redirect=%2Fsettings%2Fsecurity",
      api.server,
    );
    await render(<RouterProvider router={router} />);
    await userEvent.fill(emailField(), "ben@example.com");

    // When
    api.server.session = undefined;
    await tell("signed-out");

    // Then
    await expect.poll(() => router.state.location.href).toBe("/sign-in");
    expect(router.history.length).toBe(1);
    await expect.element(emailField()).toHaveValue("ben@example.com");
  });

  it("loads what failed while signed out, once the same member signed in again", async () => {
    // Given the accounts, opened while the message kept the page signed out.
    const router = await openWithUnsent();
    api.signedOut = true;
    await tell("changed");
    await expect.element(banner()).toBeVisible();
    await router.navigate({ to: "/settings/connected-accounts" });
    await expect.element(page.getByRole("heading", { name: "You're signed out" })).toBeVisible();

    // When
    api.signedOut = false;
    await tell("changed");

    // Then
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();
    await expect.element(unsent()).toHaveValue("Lunch");
  });

  it.each([
    {
      section: "the signed-in browsers",
      path: "/api/v0/sessions",
      words: "Loading signed-in browsers...",
    },
    { section: "two-factor authentication", path: "/api/v0/totp", words: checkingStatus },
  ] as const)(
    "says that it loads $section again once the same member signed in again",
    async ({ path, words }) => {
      // Given Security, opened beside an unsent message after the session
      // ended, whose first read said so.
      const router = await openWithUnsent();
      api.signedOut = true;
      await router.navigate({ to: "/settings/security" });
      await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
      await expect.element(banner()).toBeVisible();
      await expect.element(page.getByText(words)).not.toBeInTheDocument();

      // When its next answer is still on its way.
      api.signedOut = false;
      api.server.on("GET", path, () => new Promise<Response>(() => {}));
      await tell("changed");

      // Then
      await expect.element(banner()).not.toBeInTheDocument();
      await expect.element(page.getByText(words)).toBeVisible();
    },
  );

  it("reads again what had failed to load once the same member signed in again", async () => {
    // Given the Outbox, whose list could not be read.
    api.server.on("GET", "/api/v0/outgoing-messages", () => problem(503));
    await open("/mail/outbox");
    await expect.element(page.getByText(/^Could not load your messages\./)).toBeVisible();

    // When
    api.server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [] }));
    await tell("changed");

    // Then
    await expect.element(page.getByText("Nothing sent from amplop yet")).toBeVisible();
  });

  it("shows the session it has now once the same member signed in again", async () => {
    // Given Security, which lists the browsers signed in.
    await open("/settings/security");
    await expect.element(page.getByText(/^Firefox on Linux/)).toBeVisible();

    // When Ana's new session is listed with a newer Firefox's system.
    api.server.on("GET", "/api/v0/sessions", () =>
      data({
        sessions: [{ ...firefox, id: "0193c8a0-0000-7000-8000-000000000002", os: "macOS" }],
        maxSessions: 100,
        lastActiveDelaySeconds: 3600,
      }),
    );
    await tell("changed");

    // Then
    await expect.element(page.getByText(/^Firefox on macOS/)).toBeVisible();
  });

  it("keeps what the same member typed when a read of its page fails again", async () => {
    // Given System email with a typed server name, whose last read failed.
    const router = await open("/settings/system-email", adminSession);
    const { queryClient } = router.options.context;
    const server = page.getByRole("textbox", { name: "Server", exact: true });
    await userEvent.click(page.getByRole("button", { name: "Edit settings" }));
    await userEvent.fill(server, "smtp.other.example");
    let failed = 0;
    api.server.on("GET", "/api/v0/system-email", () => {
      failed += 1;
      return problem(503);
    });
    await queryClient.refetchQueries({ queryKey: getGetSystemEmailQueryKey() });
    expect(failed).toBe(1);

    // When
    await tell("changed");

    // Then
    await expect.poll(() => failed).toBeGreaterThan(1);
    await expect.poll(() => queryClient.isFetching() + Number(router.state.isLoading)).toBe(0);
    await expect.element(server).toHaveValue("smtp.other.example");
  });

  it("goes where the same member's rights lead now", async () => {
    // Given
    const router = await open("/mail/inbox");

    // When she became an administrator who must set up two-factor.
    api.server.session = setupSession;
    await tell("changed");

    // Then
    await expect.poll(() => router.state.location.pathname).toBe("/two-factor-setup");
    expect(startPageOpens).toEqual([]);
  });

  it("goes there also when a read of its own finds the new rights first", async () => {
    // Given the question who is signed in, on its way.
    const router = await open("/mail/inbox");
    const asked = held();
    const answered = held();
    api.server.once("GET", "/api/v0/sessions/current", async () => {
      asked.resolve();
      await answered.promise;
      return data(setupSession);
    });
    await tell("changed");
    await asked.promise;

    // When
    api.server.session = setupSession;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });
    answered.resolve();

    // Then
    await expect.poll(() => router.state.location.pathname).toBe("/two-factor-setup");
    expect(startPageOpens).toEqual([]);
  });

  it("knows its member on the setup card also once the session is out of the cache", async () => {
    // Given a card open longer than an unused read is kept.
    const router = await openSetupCard();
    router.options.context.queryClient.removeQueries({ queryKey: getGetCurrentSessionQueryKey() });
    let asked = 0;
    api.server.on("GET", "/api/v0/sessions/current", () => {
      asked += 1;
      return data(setupSession);
    });

    // When
    await tell("changed");

    // Then
    await expect.poll(() => asked).toBeGreaterThan(0);
    await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();
    expect(startPageOpens).toEqual([]);
  });

  it("is gone too when another member signs in while it loads", async () => {
    // Given Ana's accounts on their way.
    const asked = held();
    const answered = held();
    api.server.on("GET", "/api/v0/connected-accounts", async () => {
      asked.resolve();
      await answered.promise;
      return problem(503);
    });
    const opening = open("/settings/connected-accounts");
    await asked.promise;

    // When the news is heard before they come.
    api.server.session = ben;
    await tell("changed");
    answered.resolve();
    await opening;

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  it("keeps an unsent message, signed out, when the other tab found the session ended", async () => {
    // Given
    await openWithUnsent();

    // When
    api.signedOut = true;
    await tell("changed");

    // Then
    await expect.element(banner()).toBeVisible();
    await expect.element(unsent()).toHaveValue("Lunch");
    expect(startPageOpens).toEqual([]);
  });

  it("keeps its banner, never announced twice, while still nobody is signed in", async () => {
    // Given a message kept signed out.
    await openWithUnsent();
    api.signedOut = true;
    await tell("changed");
    await expect.element(banner()).toBeVisible();
    const shown = banner().element();

    // When a later change, e.g. a sign-in whose answer was lost, signed
    // nobody in.
    await tell("changed");
    await expect.element(unsentHidden()).not.toBeVisible();

    // Then the same banner is back with the page: one drawn anew would be
    // announced again.
    await expect.element(unsent()).toBeVisible();
    await expect.element(banner()).toBeVisible();
    expect(banner().element()).toBe(shown);
  });

  it("goes on as it was once the same member signed in again there", async () => {
    // Given a message kept signed out.
    await openWithUnsent();
    api.signedOut = true;
    await tell("changed");
    await expect.element(banner()).toBeVisible();

    // When
    api.signedOut = false;
    await tell("changed");

    // Then
    await expect.element(banner()).not.toBeInTheDocument();
    await expect.element(unsent()).toHaveValue("Lunch");
    expect(startPageOpens).toEqual([]);
  });

  it("says that a first two-factor setup ended once the same member signed in again there", async () => {
    // Given the setup's backup codes, not saved yet.
    const setup = off();
    const router = await appRouter("/settings/security/two-factor", setup.server);
    await render(<RouterProvider router={router} />);
    await toQr();
    await toCodes();

    // When amplop reads it as off: the new session did not start it.
    setup.totp = offStatus;
    await tell("changed");

    // Then
    await expect
      .element(page.getByText(/^This two-factor setup ended because you signed in again/))
      .toBeVisible();
    await expect.element(passwordField()).toBeVisible();
  });

  it("is gone for another member while an older read still says the first one", async () => {
    // Given the answer to a first change, still Ana's, on its way.
    await openWithUnsent();
    const asked = held();
    const answered = held();
    api.server.on("GET", "/api/v0/sessions/current", async () => {
      asked.resolve();
      await answered.promise;
      return data(memberSession);
    });
    await tell("changed");
    await asked.promise;

    // When Ben signs in before it lands.
    const benAsked = held();
    api.server.on("GET", "/api/v0/sessions/current", async () => {
      benAsked.resolve();
      return data(ben);
    });
    await tell("changed");
    await benAsked.promise;
    answered.resolve();

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
  });

  // The app makes one router; a test makes one for each page it opens.
  it("stays when a page opened before it asked, and its answer does not say who", async () => {
    // Given Ana's first page, closed before its answer, then her Inbox.
    const first = await openWithUnsent();
    const asked = held();
    const answered = held();
    api.server.once("GET", "/api/v0/sessions/current", async () => {
      asked.resolve();
      await answered.promise;
      return data({});
    });
    await tell("changed");
    await asked.promise;
    await cleanup();
    await open("/mail/inbox");
    await expect.element(page.getByText("Subject 1")).toBeVisible();

    // When
    answered.resolve();
    await expect.poll(() => first.options.context.queryClient.isFetching()).toBe(0);

    // Then
    await expect.element(page.getByText("Subject 1")).toBeVisible();
    expect(startPageOpens).toEqual([]);
  });

  it("stays when a page opened before it reads another member's session", async () => {
    // Given
    const first = await open("/mail/inbox");
    await cleanup();
    await open("/mail/inbox");
    await expect.element(page.getByText("Subject 1")).toBeVisible();

    // When
    api.server.session = ben;
    await first.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });

    // Then
    await expect.element(page.getByText("Subject 1")).toBeVisible();
    expect(startPageOpens).toEqual([]);
  });
});

describe("a page that comes under the cover", () => {
  it("has focus once uncovered when the sidebar opened it", async () => {
    // Given
    await openSecurity();
    const uncover = await pickUnderCover();

    // When
    await uncover();

    // Then
    await expect.element(coveredTitle("Registration")).toHaveFocus();
  });

  it("has the arrow keys on a list whose rows came under it", async () => {
    // Given
    await open("/settings/security");
    await expect.element(coveredTitle("Security")).toBeVisible();
    const rows = held();
    api.server.once("GET", "/api/v0/conversations", async (_, earlier) => {
      await rows.promise;
      return earlier();
    });
    await userEvent.click(page.getByRole("link", { name: "Back to mail" }));
    await expect.element(coveredTitle("Inbox")).toHaveFocus();
    const uncover = await coverPage();
    rows.resolve();
    const row = page.getByRole("row", { name: /Subject 1/, includeHidden: true });
    await expect.element(row).toBeInTheDocument();

    // When
    await uncover();

    // Then
    await expect.element(row).toHaveFocus();
  });

  it("leaves focus on a control the member went to while it loaded", async () => {
    // Given
    await openSecurity();
    const uncover = await pickUnderCover({
      meanwhile: () => sidebarLink("Members").element().focus(),
    });

    // When
    await uncover();

    // Then
    await expect.element(sidebarLink("Members")).toHaveFocus();
  });

  it("leaves the caret in a message the member went on writing while it loaded", async () => {
    // Given
    const router = await open("/compose", adminSession);
    await userEvent.type(unsent(), "Lunch");
    await router.navigate({ to: "/settings/security" });
    await expect.element(coveredTitle("Security")).toBeVisible();
    const uncover = await pickUnderCover({ meanwhile: () => unsent().element().focus() });

    // When
    await uncover();

    // Then
    await expect.element(unsent()).toHaveFocus();
  });

  it("starts at a conversation's title once uncovered when it opened from its row", async () => {
    // Given
    const { title, uncover } = await openUnderCover("/mail/inbox", goToRow);

    // When
    await uncover();

    // Then
    await expect.element(title).toHaveFocus();
  });

  it("starts at a conversation's title once uncovered, not on the list it came with", async () => {
    // Given
    const { title, uncover } = await openUnderCover("/settings/security", goNowhere);

    // When
    await uncover();

    // Then
    await expect.element(page.getByRole("row", { name: /Subject 1/ })).toBeVisible();
    await expect.element(title).toHaveFocus();
  });

  it("starts at a conversation's title once uncovered, scrolled to the message it opened at", async () => {
    // Given
    api.messages[conversation(1).id] = Array.from({ length: 30 }, (_, i) =>
      message(conversation(1), {
        id: messageId(i),
        from: [{ name: `Sender ${i}`, address: `sender${i}@example.com` }],
        unread: true,
      }),
    );
    const { title, uncover } = await openUnderCover("/mail/inbox", goToRow, messageId(20));
    const opened = page.getByRole("article", { name: /^Sender 20, /, includeHidden: true });
    await expect.element(opened).toBeInTheDocument();

    // When
    await uncover();

    // Then
    await expect.element(title).toHaveFocus();
    await expect.element(opened).toBeInViewport();
  });

  it("starts at the title of a page that opened after a conversation under it", async () => {
    // Given
    const { router, uncover } = await openUnderCover("/settings/security", goNowhere);
    await router.navigate({ to: "/settings/connected-accounts" });
    await expect.element(coveredTitle("Connected accounts")).toBeInTheDocument();

    // When
    await uncover();

    // Then
    await expect.element(coveredTitle("Connected accounts")).toHaveFocus();
  });

  it("leaves focus where it was when the member pressed a key after a conversation opened under it", async () => {
    // Given
    const { uncover } = await openUnderCover("/mail/inbox", goToRow);
    await userEvent.keyboard("{ArrowUp}");

    // When
    await uncover();

    // Then
    await expect.element(page.getByRole("row", { name: /Subject 1/ })).toHaveFocus();
  });

  it("leaves the caret in a message being written as a conversation opens under it", async () => {
    // Given
    const { uncover } = await openUnderCover("/compose", async () => {
      await userEvent.type(unsent(), "Lunch");
    });

    // When
    await uncover();

    // Then
    await expect.element(unsent()).toHaveFocus();
  });

  it("leaves focus in the sidebar on Back", async () => {
    // Given
    const router = await openSecurity();
    api.server.on("GET", "/api/v0/registration/settings", () => data(registrationClosed));
    sidebarLink("Registration").element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(coveredTitle("Registration")).toHaveFocus();
    sidebarLink("Registration").element().focus();
    const uncover = await coverPage(adminSession);
    router.history.back();
    await expect.element(coveredTitle("Security")).toBeInTheDocument();

    // When
    await uncover();

    // Then
    await expect.element(sidebarLink("Registration")).toHaveFocus();
  });
});

/**
 * endWhileSignInOpens ends the session on Security, whose sign-in then waits
 * for who is signed in until the test resolves the returned who. It returns the
 * router too.
 */
async function endWhileSignInOpens() {
  const router = await open("/settings/security");
  await expect.element(signOutButton()).toBeEnabled();
  const who = keepSilent("/api/v0/sessions/current");
  api.signedOut = true;
  await router.options.context.queryClient.refetchQueries({
    queryKey: getListConnectedAccountsQueryKey(),
  });
  await expect.poll(() => router.latestLocation.pathname).toBe("/sign-in");
  return { router, who };
}

/**
 * openSecurityOfAna opens Security for a member whose mail account has an
 * address of its own, so that only the member menu names them.
 */
async function openSecurityOfAna() {
  api = mailApi([conversation(1)], [listedAccount(1, "mail@example.com")]);
  api.server.on("GET", "/api/v0/totp", () => data(twoFactorOn));
  api.server.on("GET", "/api/v0/sessions", () =>
    data({ sessions: [firefox], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
  );
  const router = await open("/settings/security");
  await expect.element(signOutButton()).toBeEnabled();
  return router;
}

const memberButton = (session: CurrentSession) => page.getByRole("button", { name: session.email });

/**
 * answerOnce keeps the next answer on who is signed in, which names session's
 * member, until the test calls resolve; asked is done once amplop was asked.
 */
function answerOnce(session: CurrentSession) {
  const asked = held();
  const answered = held();
  api.server.once("GET", "/api/v0/sessions/current", async () => {
    asked.resolve();
    await answered.promise;
    return data(session);
  });
  return { asked: asked.promise, resolve: answered.resolve };
}

/**
 * endBy401 has one read of router's page find that its session ended, while the
 * server names whoever is signed in by now to the next one that asks.
 */
async function endBy401(router: Awaited<ReturnType<typeof open>>) {
  api.server.once("GET", "/api/v0/connected-accounts", () =>
    problem(401, "/api/v0/problems/unauthenticated"),
  );
  await router.options.context.queryClient.refetchQueries({
    queryKey: getListConnectedAccountsQueryKey(),
  });
}

/**
 * inboxOnItsWay ends the session on Security and has sign-in's guard hear that
 * the same member signed in again. It returns while their Inbox still opens,
 * which it does until the test calls inbox.resolve, with the words shown since.
 */
async function inboxOnItsWay() {
  const router = await openSecurityOfAna();
  // Its code is here by then, so it would show at once.
  await router.preloadRoute({ to: "/mail/$place", params: { place: "inbox" } });
  // The app's guard asks nothing that sign-in's has not, and the Inbox draws
  // before its reads, so no answer of the server's can hold it back.
  const inbox = held();
  const app = router.routesById["/_app"].options;
  const guard = app.beforeLoad;
  if (!guard) throw new Error("The signed-in app has no guard.");
  vi.spyOn(app, "beforeLoad").mockImplementation(async (match) => {
    const heard = await guard(match);
    await inbox.promise;
    return heard;
  });
  await endBy401(router);
  const words = wordsShown();
  await expect.poll(() => router.latestLocation.pathname).toBe("/");
  await twoFrames();
  // Else the news would find the Inbox open, and cover it.
  expect(memberButton(memberSession).query()).toBeNull();
  return { inbox, words };
}

describe("a session that ends in this tab", () => {
  it("leaves no way back to its page once the member signs out there while sign-in opens", async () => {
    // Given
    const { router, who } = await endWhileSignInOpens();

    // When
    await tell("signed-out");

    // Then the tab starts over, and stays gone once sign-in is there.
    await expect.poll(() => startPageOpens).toEqual([""]);
    who.resolve();
    await expect.poll(() => router.state.resolvedLocation?.pathname).toBe("/sign-in");
    await twoFrames();
    expect(document.body.textContent.trim()).toBe("");
    expect(startPageOpens).toEqual([""]);
  });

  it.each([
    { signedIn: "nobody", session: undefined, opens: "sign-in", shown: signedOutNotice },
    {
      signedIn: "the same member",
      session: memberSession,
      opens: "their Inbox",
      shown: () => page.getByRole("button", { name: memberSession.email }),
    },
    {
      signedIn: "another member",
      session: ben,
      opens: "their Inbox",
      shown: () => page.getByRole("button", { name: ben.email }),
    },
  ])(
    "opens $opens when the session changes there while sign-in opens and $signedIn is signed in",
    async ({ session, shown }) => {
      // Given
      const { who } = await endWhileSignInOpens();
      const words = wordsShown();

      // When
      api.server.session = session;
      await tell("changed");
      await twoFrames();

      // Then the page of before never comes back, covered or not.
      expect(coveredTitle("Security").query()).toBeNull();
      who.resolve();
      await expect.element(shown()).toBeVisible();
      expect(words.filter((seen) => /Security/.test(seen))).toEqual([]);
      expect(startPageOpens).toEqual([]);
    },
  );

  it.each([
    { last: "older", newerFirst: true },
    { last: "newer", newerFirst: false },
  ])(
    "opens the Inbox of the member who signed in there while sign-in asked, the $last answer last",
    async ({ newerFirst }) => {
      // Given sign-in's guard asking, and an answer that says the first member.
      const router = await openSecurityOfAna();
      const older = answerOnce(memberSession);
      await endBy401(router);
      await older.asked;
      const words = wordsShown();

      // When
      api.server.session = ben;
      const newer = answerOnce(ben);
      await tell("changed");
      await newer.asked;
      const [first, second] = newerFirst ? [newer, older] : [older, newer];
      first.resolve();
      await twoFrames();
      second.resolve();

      // Then no page shows the first member, whose own page never comes back.
      await expect.element(memberButton(ben)).toBeVisible();
      await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
      expect(words.filter((seen) => /ana@example\.com|Security/.test(seen))).toEqual([]);
    },
  );

  it("starts over once another member signed in there, and never shows the Inbox on its way", async () => {
    // Given the same member signed in again, as sign-in's guard heard.
    const { inbox, words } = await inboxOnItsWay();

    // When the Inbox could open before amplop says who is signed in now.
    const now = answerOnce(ben);
    await tell("changed");
    await now.asked;
    inbox.resolve();
    await twoFrames();
    await twoFrames();
    now.resolve();

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
    expect(words.filter((seen) => seen.includes(memberSession.email))).toEqual([]);
  });

  it("opens sign-in in place of the Inbox on its way once nobody is signed in any more", async () => {
    // Given
    const { inbox, words } = await inboxOnItsWay();

    // When
    api.signedOut = true;
    await tell("changed");
    inbox.resolve();

    // Then
    await expect.element(signedOutNotice()).toBeVisible();
    expect(words.filter((seen) => seen.includes(memberSession.email))).toEqual([]);
    expect(startPageOpens).toEqual([]);
  });

  it("opens the Inbox of the same member, signed in again, when the news comes as it opens", async () => {
    // Given
    const { inbox, words } = await inboxOnItsWay();

    // When
    await tell("changed");
    inbox.resolve();

    // Then
    await expect.element(memberButton(memberSession)).toBeVisible();
    expect(words.filter((seen) => /Security|Email address/.test(seen))).toEqual([]);
    expect(startPageOpens).toEqual([]);
  });

  it("opens sign-in with the way back, and tells nothing more, when other tabs' sessions ended too", async () => {
    // Given
    const { router, who } = await endWhileSignInOpens();
    const news = anotherTab();

    // When
    await tell("changed");
    await tell("changed");
    who.resolve();

    // Then
    await expect.element(signedOutNotice()).toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/settings/security" });
    await tell("signed-out");
    await expect.poll(() => news).toEqual(["changed", "changed", "signed-out"]);
  });

  it.each([
    { how: "is refused", answer: () => problem(500) },
    { how: "is lost", answer: lose },
  ])("opens sign-in when what its guard asks after the news $how", async ({ answer }) => {
    // Given
    const router = await openSecurityOfAna();
    const older = answerOnce(memberSession);
    await endBy401(router);
    await older.asked;

    // When
    api.server.once("GET", "/api/v0/sessions/current", answer);
    await tell("changed");
    older.resolve();

    // Then
    await expect.element(signedOutNotice()).toBeVisible();
  });

  it.each([
    { how: "is refused", answer: () => problem(500) },
    { how: "is lost", answer: lose },
  ])("says so in place of the Inbox on its way when what it asks $how", async ({ answer }) => {
    // Given
    const { inbox, words } = await inboxOnItsWay();

    // When
    api.server.session = ben;
    api.server.once("GET", "/api/v0/sessions/current", answer);
    await tell("changed");
    inbox.resolve();

    // Then the next try finds the other member.
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.poll(() => startPageOpens.length).toBe(1);
    expect(words.filter((seen) => seen.includes(memberSession.email))).toEqual([]);
  });

  it("opens the next member's page once the connection lost with the news is back", async () => {
    // Given
    const { inbox, words } = await inboxOnItsWay();
    onTestFinished(() => onlineManager.setOnline(true));

    // When
    api.server.session = ben;
    onlineManager.setOnline(false);
    await tell("changed");
    inbox.resolve();
    await twoFrames();
    await twoFrames();
    onlineManager.setOnline(true);

    // Then
    await expect.poll(() => startPageOpens).toEqual([""]);
    expect(words.filter((seen) => seen.includes(memberSession.email))).toEqual([]);
  });

  it("keeps a sign-in already open, and what is typed there, when the same member signs in there", async () => {
    // Given
    const router = await openSecurityOfAna();
    api.signedOut = true;
    await endBy401(router);
    await expect.element(signedOutNotice()).toBeVisible();
    await userEvent.fill(emailField(), "cy@example.com");

    // When
    api.signedOut = false;
    api.server.session = memberSession;
    await tell("changed");

    // Then
    const { queryClient } = router.options.context;
    await expect.poll(() => queryClient.isFetching() + Number(router.state.isLoading)).toBe(0);
    await expect.element(emailField()).toHaveValue("cy@example.com");
  });

  it("tells the other tabs once, however many reads find it ended", async () => {
    // Given
    const router = await open("/settings/security");
    await expect.element(signOutButton()).toBeEnabled();
    const news = anotherTab();

    // When
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({ type: "active" });

    // Then a last message, heard in the order sent, comes after no other.
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    await tell("signed-out");
    await expect.poll(() => news).toEqual(["changed", "signed-out"]);
  });

  it("tells them once a member leaves the page it kept for their unsent message", async () => {
    // Given
    const router = await openWithUnsent();
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });
    await expect.element(banner()).toBeVisible();
    const news = anotherTab();

    // When
    await userEvent.click(page.getByRole("link", { name: "sign in" }));
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Discard" }));

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    await tell("signed-out");
    await expect.poll(() => news).toEqual(["changed", "signed-out"]);
  });
});

const created = 201;

/**
 * sendStep answers the open step of sign-in, "password" or "code", as the
 * visitor does.
 */
async function sendStep(step: string): Promise<void> {
  if (step === "code") {
    await userEvent.type(
      page.getByRole("textbox", { name: "Authenticator code" }),
      "123456{Enter}",
    );
    return;
  }
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
  await userEvent.type(page.getByLabelText("Password", { exact: true }), "test-only-password");
  await userEvent.click(page.getByRole("button", { name: "Sign in", exact: true }));
}

/**
 * openSignIn opens sign-in at step, which the server answers with answer,
 * and returns the router.
 */
async function openSignIn(step: string, answer: Handler) {
  const codeNext: SignInResult = { step: "totp" };
  const server = fakeServer();
  server.on("POST", "/api/v0/sessions", () => data(codeNext, created));
  server.on("POST", step === "code" ? "/api/v0/sessions/totp" : "/api/v0/sessions", answer);
  const router = await appRouter("/sign-in", server);
  await render(<RouterProvider router={router} />);
  if (step === "code") {
    await sendStep("password");
    await userEvent.click(page.getByRole("textbox", { name: "Authenticator code" }));
  }
  return router;
}

describe("a sign-in", () => {
  it.each([
    {
      step: "password",
      outcome: "refused",
      answer: () => problem(401, "/api/v0/problems/invalid-credentials"),
      told: [],
    },
    { step: "password", outcome: "lost", answer: () => lose(), told: ["changed"] },
    {
      step: "code",
      outcome: "refused",
      answer: () => problem(422, "/api/v0/problems/invalid-sign-in-code"),
      told: [],
    },
    { step: "code", outcome: "lost", answer: () => lose(), told: ["changed"] },
  ])("whose $step is $outcome tells the other tabs $told", async ({ step, answer, told }) => {
    // Given
    await openSignIn(step, answer);
    const news = anotherTab();

    // When
    await sendStep(step);
    await expect.element(page.getByRole("alert")).toBeVisible();

    // Then a last message, heard in the order sent, comes after no other.
    await tell("signed-out");
    await expect.poll(() => news).toEqual([...told, "signed-out"]);
  });

  it("that asks for a code next keeps what the browser holds for the member signed in, and tells the other tabs nothing", async () => {
    // Given a value the browser keeps for that member.
    const codeNext: SignInResult = { step: "totp" };
    await openSignIn("password", () => data(codeNext, created));
    sessionStorage.setItem("amplop-test", "Ana's");
    const news = anotherTab();

    // When
    await sendStep("password");
    await expect.element(page.getByRole("textbox", { name: "Authenticator code" })).toBeVisible();

    // Then a last message, heard in the order sent, comes after no other.
    expect(sessionStorage.getItem("amplop-test")).toBe("Ana's");
    await tell("signed-out");
    await expect.poll(() => news).toEqual(["signed-out"]);
  });

  it.each(["password", "code"])(
    "tells the other tabs also when its page was left before the %s was answered",
    async (step) => {
      // Given
      const asked = held();
      const answered = held();
      const router = await openSignIn(step, async () => {
        asked.resolve();
        await answered.promise;
        const signedIn: SignInResult = { step: "complete" };
        return data(signedIn, created);
      });
      const news = anotherTab();
      await sendStep(step);
      await asked.promise;
      await router.navigate({ to: "/forgot-password" });
      await expect.element(page.getByRole("button", { name: "Sign in" })).not.toBeInTheDocument();

      // When
      answered.resolve();

      // Then
      await expect.poll(() => news).toEqual(["changed"]);
    },
  );
});

/**
 * passwordChanged answers a reset that worked.
 */
const passwordChanged = () => data({ email: "ana@example.com" });

/**
 * openReset opens the page of a reset link, whose reset the server answers
 * with answer, and returns the router.
 */
async function openReset(answer: Handler) {
  const server = fakeServer();
  server.on("POST", "/api/v0/password-reset/links/redeem", answer);
  const router = await appRouter("/reset-password#secret=abc", server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * sendReset chooses a new password and sends it, as the visitor does.
 */
async function sendReset(): Promise<void> {
  await userEvent.fill(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
  for (const name of ["New password", "Confirm new password"])
    // oxlint-disable-next-line no-await-in-loop -- one field at a time.
    await userEvent.fill(page.getByLabelText(name, { exact: true }), "a long new password");
  await userEvent.click(page.getByRole("button", { name: "Change password" }));
}

// README.md, "When a session ends on an open page": a reset signs the
// account out everywhere, so it clears what this tab holds and tells the
// other tabs, once it worked or might have.
describe("a password reset", () => {
  it.each([
    {
      outcome: "done",
      answer: passwordChanged,
      shows: () => page.getByText(/Your password is changed\./u),
      does: "clears what this tab holds and tells the others",
      kept: null,
      told: ["changed"],
    },
    {
      outcome: "lost",
      answer: () => lose(),
      shows: () => page.getByRole("alert"),
      does: "clears what this tab holds and tells the others",
      kept: null,
      told: ["changed"],
    },
    {
      outcome: "refused",
      answer: () => problem(404, "/api/v0/problems/password-reset-link-invalid"),
      shows: () => page.getByRole("heading", { name: "This link no longer works" }),
      does: "keeps what this tab holds and tells the others nothing",
      kept: "Ana's",
      told: [],
    },
  ])("that is $outcome $does", async ({ answer, shows, kept, told }) => {
    // Given a value the browser keeps for the member.
    await openReset(answer);
    sessionStorage.setItem("amplop-test", "Ana's");
    const news = anotherTab();

    // When
    await sendReset();
    await expect.element(shows()).toBeVisible();

    // Then a last message, heard in the order sent, comes after no other.
    expect(sessionStorage.getItem("amplop-test")).toBe(kept);
    await tell("signed-out");
    await expect.poll(() => news).toEqual([...told, "signed-out"]);
  });

  it("that amplop refuses while it updates changes nothing here or in the other tabs", async () => {
    // Given
    const clock = fakeClock();
    await openReset(passwordChanged);
    copyThatUpdates("updating");
    sessionStorage.setItem("amplop-test", "Ana's");
    const news = anotherTab();

    // When
    await sendReset();
    await seconds(clock, 2);
    await expect.element(page.getByRole("alert")).toMatchTextContent(updatingDetail);

    // Then
    expect(sessionStorage.getItem("amplop-test")).toBe("Ana's");
    await tell("signed-out");
    await expect.poll(() => news).toEqual(["signed-out"]);
  });

  it("tells the other tabs also when its page was left before the answer", async () => {
    // Given
    const asked = held();
    const answered = held();
    const router = await openReset(async () => {
      asked.resolve();
      await answered.promise;
      return passwordChanged();
    });
    const news = anotherTab();
    await sendReset();
    await asked.promise;
    await router.navigate({ to: "/forgot-password" });
    await expect
      .element(page.getByRole("button", { name: "Change password" }))
      .not.toBeInTheDocument();

    // When
    answered.resolve();

    // Then
    await expect.poll(() => news).toEqual(["changed"]);
  });
});
