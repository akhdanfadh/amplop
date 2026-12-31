import { onlineManager } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import {
  getCurrentSession,
  getGetCurrentSessionQueryKey,
  getListAccountProvidersQueryKey,
  getListMembersQueryKey,
} from "@/api/generated/amplop";
import type {
  CurrentSession,
  ListedMembers,
  ListedSession,
  TotpStatus,
} from "@/api/generated/model";
import { unseenMs } from "@/components/hold-until-seen";
import { toQr, totpApi } from "@/features/identity/totp/test/helpers";
import { sessionFreshMs } from "@/api/session";
import { buildRouter } from "@/router";
import { appRouter } from "@/test/app-router";
import { fakeClock, seconds, type Clock } from "@/test/clock";
import { boxOf } from "@/test/layout";
import {
  conversation,
  listedAccount,
  mailApi,
  outgoingMessage,
  type MailApi,
} from "@/test/mail-api";
import { ownSignOut } from "@/test/own-sign-out";
import { rememberQueryClient } from "@/test/query-client";
import {
  adminSession,
  atGateway,
  copyThatUpdates,
  data,
  lose,
  memberSession,
  noCopy,
  problem,
  testedSystemEmail,
  updatingDetail,
  type Copy,
} from "@/test/server";
import { tell } from "@/test/tell";
import { doubleTextSize } from "@/test/text-size";
import { fullSize, phoneSize } from "@/test/viewport";

// The tests of what the app does while amplop starts or updates
// (web/README.md "While amplop starts or updates"), through its own pages.
// What a Sign out does then is in sign-out.browser.test.tsx, and a sign-in in
// features/identity/auth/sign-in-page.browser.test.tsx.

const inbox = "/mail/inbox";
/**
 * longAfterMs in api/updating.ts: when an update takes long, or is silent.
 */
const longMs = 5 * 60_000;
const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};
const firefox: ListedSession = {
  id: "0193c8a0-0000-7000-8000-000000000001",
  browser: "Firefox",
  os: "Linux",
  signedInAt: "2026-11-01T10:00:00Z",
  signedInFrom: "203.0.113.7",
  lastActiveAt: "2026-11-01T10:00:00Z",
  current: true,
};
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

/**
 * Any words by which the app says that a request failed.
 */
const failureWords = /Couldn't|Can't reach|isn't answering|took too long/;

const landmark = (name: string) => page.getByRole("region", { name });
/**
 * banner finds the updating banner where it is announced as it appears (WCAG
 * 2.2, 4.1.3).
 */
const banner = () => page.getByRole("status").getByRole("region", { name: "Updating" });
const button = (name: string) => page.getByRole("button", { name, exact: true });
const row = (n: number) => page.getByRole("row", { name: new RegExp(`Subject ${n},`) });
const title = (name: string) => page.getByRole("heading", { level: 1, name });

/**
 * serve returns the server of who, a visitor for null, with two
 * conversations, one account, and the settings pages' reads.
 */
function serve(who: CurrentSession | null = memberSession): MailApi {
  const api = mailApi([conversation(1), conversation(2)], [listedAccount(1, "ana@example.com")]);
  api.server.session = who ?? undefined;
  api.server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  api.server.on("GET", "/api/v0/sessions", () =>
    data({ sessions: [firefox], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
  );
  api.server.on("GET", "/api/v0/members", () => data(members));
  return api;
}

/**
 * open renders the app at address on api, whose copy of amplop is ready
 * until the test says otherwise.
 */
async function open(address: string, api = serve(), size = fullSize) {
  await page.viewport(size.width, size.height);
  const clock = fakeClock();
  const router = await appRouter(address, api.server);
  const copy = copyThatUpdates();
  await render(<RouterProvider router={router} />);
  await clock.advance(0);
  return { api, clock, copy, router };
}

/**
 * openFresh renders the app at address as a browser that loads it while amplop
 * updates, so before it has read anything.
 */
async function openFresh(address: string, api = serve()) {
  const clock = fakeClock();
  api.server.install();
  const copy = copyThatUpdates("updating");
  const router = buildRouter(createMemoryHistory({ initialEntries: [address] }));
  rememberQueryClient(router.options.context.queryClient);
  await render(<RouterProvider router={router} />);
  await clock.advance(0);
  return { clock, copy, router };
}

/**
 * startUpdate has copy update, and one read hear of it, as an open page's next
 * poll does.
 */
function startUpdate(copy: Copy): void {
  copy.state = "updating";
  void getCurrentSession().catch(() => undefined);
}

/**
 * showUpdate starts the update and waits until the app says so.
 */
async function showUpdate(clock: Clock, copy: Copy): Promise<void> {
  startUpdate(copy);
  await seconds(clock, 3);
  await expect.element(banner()).toBeVisible();
}

/**
 * loseCancel presses Cancel setup, whose answer is lost as amplop stops for
 * an update.
 */
async function loseCancel(): Promise<{ clock: Clock; question: Locator }> {
  const api = totpApi({
    status: "off",
    backupCodesLeft: 0,
    backupCodesWaiting: false,
    offered: true,
  });
  const clock = fakeClock();
  const router = await appRouter("/settings/security/two-factor", api.server);
  const copy = copyThatUpdates();
  await render(<RouterProvider router={router} />);
  await clock.advance(0);
  await toQr();
  api.server.on("DELETE", "/api/v0/totp/enrollment", () => {
    copy.state = "updating";
    return lose();
  });
  await userEvent.click(button("Cancel setup"));
  await clock.advance(0);
  await clock.advance(unseenMs);
  const question = page.getByRole("alertdialog", { name: "Cancel setup?" });
  await userEvent.click(question.getByRole("button", { name: "Cancel setup" }));
  return { clock, question };
}

describe("an open page while amplop updates", () => {
  it.each([
    { address: inbox, session: memberSession },
    { address: "/settings/security", session: memberSession },
    { address: "/sign-in", session: null },
  ])("says so in a banner on $address until amplop is ready", async ({ address, session }) => {
    // Given
    const { clock, copy } = await open(address, serve(session));

    // When
    await showUpdate(clock, copy);

    // Then
    await expect.element(banner()).toMatchTextContent(/^amplop is starting or updating, so/u);
    copy.state = "ready";
    await seconds(clock, 1);
    await expect.element(banner()).not.toBeInTheDocument();
  });

  it("keeps its mail, says no other failure, and shows the new mail after it", async () => {
    // Given
    const { api, clock, copy } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    await showUpdate(clock, copy);

    // When its polls come due while the update fails and starts again.
    const seen: string[] = [];
    for (const state of ["gone", "updating", "gone"] as const) {
      copy.state = state;
      // oxlint-disable-next-line no-await-in-loop -- one try after another.
      await seconds(clock, 20);
      seen.push(document.body.innerText);
    }

    // Then
    for (const words of seen) {
      expect(words).toContain(
        "amplop is starting or updating, so nothing can be loaded or saved. Keep this tab open, and you can go on from here once it's ready.",
      );
      expect(words).toContain("Subject 2");
      expect(words).not.toMatch(failureWords);
    }
    api.conversations.push(conversation(3));
    copy.state = "ready";
    await seconds(clock, 2);
    await expect.element(row(3)).toBeVisible();
  });

  it.each([
    {
      stage: "takes over 5 minutes",
      state: "updating",
      words:
        "amplop is taking longer than usual to start or update, so nothing can be loaded or saved. Ask your administrator to check amplop's log, and keep this tab open: you can go on from here once it's ready.",
    },
    {
      stage: "is not heard of for 5 minutes",
      state: "gone",
      words:
        "amplop isn't answering, so nothing can be loaded or saved. Ask your administrator to check amplop's log, and keep this tab open: you can go on from here once it's ready.",
    },
  ] as const)("says when amplop $stage", async ({ state, words }) => {
    // Given
    const { clock, copy } = await open(inbox);
    await showUpdate(clock, copy);

    // When
    copy.state = state;
    await clock.advance(longMs);
    await seconds(clock, 2);

    // Then
    await expect.element(banner()).toHaveTextContent(words);
  });

  it.each([
    { address: inbox, session: memberSession },
    { address: "/sign-in", session: null },
  ])(
    "puts the banner under the one for no connection on $address",
    async ({ address, session }) => {
      // Given
      const { clock, copy } = await open(address, serve(session));
      await showUpdate(clock, copy);

      // When
      onlineManager.setOnline(false);

      // Then
      await expect.element(banner()).toBeBelow(landmark("Offline"));
    },
  );

  // DESIGN.md "Feedback" gives the order.
  it("puts the banner over those for syncing stopped, maintenance, a change of system email, and the setup still owed", async () => {
    // Given an administrator whose address is not verified, and whose amplop no
    // longer syncs, is under maintenance, and had its system email changed.
    const api = serve({ ...adminSession, emailVerified: false, underMaintenance: true });
    api.server.on("GET", "/api/v0/connected-accounts", () =>
      data({ accounts: api.accounts, syncStopped: true }),
    );
    api.server.on("GET", "/api/v0/system-email", () =>
      data({ settings: { ...testedSystemEmail, changeShownUntil: "2026-11-19T09:38:00Z" } }),
    );
    const { clock, copy } = await open(inbox, api);
    await expect.element(landmark("Setup reminders")).toBeVisible();

    // When
    await showUpdate(clock, copy);

    // Then
    await expect.element(landmark("Mail sync stopped")).toBeBelow(banner());
    await expect.element(landmark("Maintenance")).toBeBelow(landmark("Mail sync stopped"));
    await expect.element(landmark("System email changed")).toBeBelow(landmark("Maintenance"));
    await expect.element(landmark("Setup reminders")).toBeBelow(landmark("System email changed"));
  });

  it("puts the banner under the one for an ended session in a window over the whole page", async () => {
    // Given a typed message, which keeps the page of a session that ended.
    const { api, clock, copy } = await openTyped(phoneSize);
    api.server.session = undefined;
    await getCurrentSession().catch(() => undefined);
    const held = page.getByRole("dialog");
    await expect.element(held.getByRole("region", { name: "Signed out" })).toBeVisible();

    // When
    startUpdate(copy);
    await seconds(clock, 3);

    // Then
    await expect
      .element(held.getByRole("region", { name: "Updating" }))
      .toBeBelow(held.getByRole("region", { name: "Signed out" }));
  });

  it.each([
    ["beside the page", fullSize],
    ["over the whole page", phoneSize],
  ])("shows one banner with a new message open %s", async (_, size) => {
    // Given
    const { clock, copy } = await open("/compose", serve(), size);
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toBeVisible();

    // When
    startUpdate(copy);
    await seconds(clock, 3);

    // Then
    await expect.element(banner()).toBeVisible();
    expect(banner().elements()).toHaveLength(1);
  });

  it.each([
    { holds: "a message just sent", openWindow: openSent, says: /^Sent/u },
    { holds: "no form yet, as its accounts load", openWindow: openLoading, says: /^Loading/u },
  ])("shows one banner in a window over the whole page with $holds", async (window) => {
    // Given
    const { clock, copy } = await window.openWindow();
    const held = page.getByRole("dialog");
    await expect.element(held.getByText(window.says)).toBeVisible();

    // When
    startUpdate(copy);
    await seconds(clock, 3);

    // Then
    await expect.element(held.getByRole("region", { name: "Updating" })).toBeVisible();
    expect(banner().elements()).toHaveLength(1);
  });

  it("lets Sign out on Security be pressed again after it was refused, while the checks of the session and of the browsers' list wait", async () => {
    // Given a last read of the session that is no longer fresh.
    const { clock, copy } = await open("/settings/security");
    const signOut = ownSignOut();
    await expect.element(signOut).toBeEnabled();
    await clock.advance(sessionFreshMs);
    startUpdate(copy);

    // When
    await userEvent.click(signOut);
    await seconds(clock, 3);

    // Then
    await expect.element(page.getByText(/^You're still signed in/u)).toBeVisible();
    await expect.element(banner()).toBeVisible();
    await expect.element(signOut).toBeEnabled();
  });

  it.each([
    {
      which: "one other browser",
      path: "/api/v0/sessions/{id}",
      place: () => page.getByRole("listitem").filter({ hasText: "Chrome on macOS" }),
      ask: async () => {},
      press: "Sign out",
      says: /Chrome on macOS might still be signed in\. Try again\./,
    },
    {
      which: "all other browsers",
      path: "/api/v0/sessions/others",
      place: () => page.getByRole("alertdialog", { name: "Sign out of all other browsers?" }),
      ask: async (clock: Clock) => {
        await userEvent.click(button("Sign out of all other browsers"));
        await clock.advance(0);
        await clock.advance(unseenMs);
      },
      press: "Sign out of other browsers",
      says: /Other browsers might still be signed in\. Try again\./,
    },
  ] as const)(
    "says once the update shows, not before, that signing out $which might not have worked",
    async ({ path, place, ask, press, says }) => {
      // Given a sign-out whose answer is lost as amplop stops.
      const api = serve();
      const chrome = {
        ...firefox,
        id: "0193c8a0-0000-7000-8000-000000000002",
        browser: "Chrome",
        os: "macOS",
        current: false,
      };
      api.server.on("GET", "/api/v0/sessions", () =>
        data({ sessions: [firefox, chrome], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
      );
      const { clock, copy } = await open("/settings/security", api);
      await expect.element(button("Sign out of all other browsers")).toBeEnabled();
      api.server.on("DELETE", path, () => {
        copy.state = "updating";
        return lose();
      });
      await ask(clock);
      const pressed = place().getByRole("button", { name: press, exact: true });

      // When
      await userEvent.click(pressed);
      await seconds(clock, 1);

      // Then
      await expect.element(place().getByRole("button", { name: "Signing out..." })).toBeVisible();
      expect(place().getByRole("alert").query()).toBeNull();
      await seconds(clock, 2);
      await expect.element(place().getByText(says)).toBeVisible();
      await expect.element(pressed).toBeEnabled();
      await expect.element(banner()).toBeVisible();
    },
  );

  it("says in the question of Cancel setup that a lost answer might not have worked", async () => {
    // Given
    const { clock, question } = await loseCancel();

    // When the update shows
    await seconds(clock, 3);

    // Then
    await expect.element(question.getByText(/This might not have worked\./)).toBeVisible();
    await expect.element(banner()).toBeVisible();
  });

  it("lets the question of Cancel setup be left while a lost answer can't be looked up", async () => {
    // Given
    const { clock, question } = await loseCancel();
    await seconds(clock, 3);

    // When
    await userEvent.click(question.getByRole("button", { name: "Keep setting up" }));

    // Then
    await expect.element(question).not.toBeInTheDocument();
  });

  it.each([
    { marked: "its read", queryKey: getListMembersQueryKey() },
    { marked: "the session", queryKey: getGetCurrentSessionQueryKey() },
  ])(
    "opens a page read before from memory, also when $marked was marked out of date",
    async ({ queryKey }) => {
      // Given
      const { clock, copy, router } = await open("/settings/members", serve(adminSession));
      await expect.element(page.getByText("bo@example.com")).toBeVisible();
      await router.navigate({ to: "/settings/security" });
      await showUpdate(clock, copy);
      void router.options.context.queryClient.invalidateQueries({ queryKey });

      // When
      void router.navigate({ to: "/settings/members" });
      await seconds(clock, 2);

      // Then
      await expect.element(page.getByText("bo@example.com")).toBeVisible();
    },
  );

  it("opens a page never read once amplop is ready", async () => {
    // Given
    const { clock, copy, router } = await open("/settings/security", serve(adminSession));
    await showUpdate(clock, copy);

    // When
    void router.navigate({ to: "/settings/members" });
    await seconds(clock, 2);
    await expect.element(page.getByText("Loading...")).toBeVisible();
    copy.state = "ready";
    await seconds(clock, 2);

    // Then
    await expect.element(page.getByText("bo@example.com")).toBeVisible();
  });

  it.each([
    {
      failed: "a part of a page",
      address: "/settings/security",
      path: "/api/v0/sessions",
      shown: /^Firefox on Linux/u,
    },
    {
      failed: "a whole page",
      address: "/settings/members",
      path: "/api/v0/members",
      shown: /^bo@example\.com$/u,
    },
  ] as const)(
    "reads $failed again that failed as the old copy stopped, and nothing else",
    async ({ address, path, shown }) => {
      // Given a page whose read met the proxy's 502.
      const { api, clock, copy, router } = await open(inbox, serve(adminSession));
      atGateway("GET", path, noCopy);
      void router.navigate({ to: address });
      await expect.element(button("Try again")).toBeVisible();
      const accountReads = () =>
        api.server.requests.filter((asked) => asked.path === "/api/v0/connected-accounts").length;
      const before = accountReads();

      // When
      await showUpdate(clock, copy);
      copy.state = "ready";
      await seconds(clock, 2);

      // Then
      await expect.element(page.getByText(shown)).toBeVisible();
      await expect.element(button("Try again")).not.toBeInTheDocument();
      expect(before).toBeGreaterThan(0);
      expect(accountReads()).toBe(before);
    },
  );

  it("keeps an open page after it, also when what its loader reads would fail now", async () => {
    // Given Connected accounts, read before, one of its loader's reads marked
    // out of date.
    const api = serve();
    const providers = "/api/v0/connected-accounts/providers";
    api.server.on("GET", providers, () => data({ offered: ["gmail"] }));
    const { clock, copy, router } = await open("/settings/connected-accounts", api);
    await expect.element(title("Connected accounts")).toBeVisible();
    await showUpdate(clock, copy);
    void router.options.context.queryClient.invalidateQueries({
      queryKey: getListAccountProvidersQueryKey(),
      refetchType: "none",
    });
    api.server.on("GET", providers, () => problem(500));

    // When
    copy.state = "ready";
    await seconds(clock, 10);

    // Then
    await expect.element(title("Connected accounts")).toBeVisible();
    expect(page.getByText("Couldn't load this page").query()).toBeNull();
  });

  it.each([
    { control: "a mail's row", find: () => row(2) },
    { control: "the search field", find: () => page.getByRole("searchbox") },
  ])(
    "covers the page with the card after another tab's news, then gives $control its focus back",
    async ({ find }) => {
      // Given
      const { clock, copy } = await open(inbox);
      await expect.element(row(2)).toBeVisible();
      find().element().focus();
      await showUpdate(clock, copy);

      // When
      await tell("changed");
      await seconds(clock, 1);

      // Then, also once the tab's own question has waited its longest, each
      // stage's title has focus, so a screen reader reads it. No ring shows,
      // since the member pressed nothing.
      const first = title("amplop is starting or updating");
      await expect.element(first).toHaveFocus();
      await expect.element(first).toHaveStyle("outline-style: none");
      await clock.advance(longMs);
      await seconds(clock, 2);
      await expect.element(title("amplop is taking longer than usual")).toHaveFocus();
      copy.state = "ready";
      await seconds(clock, 2);
      await expect.element(row(2)).toBeVisible();
      await expect.element(find()).toHaveFocus();
    },
  );

  it("gives the card's title focus also as the page is covered a second time", async () => {
    // Given a page covered in one update already, and a second update. Focus is
    // in a text field, which a title leaves it in unless the page is hidden.
    const { clock, copy } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    const search = page.getByRole("searchbox");
    search.element().focus();
    const card = title("amplop is starting or updating");
    await showUpdate(clock, copy);
    await tell("changed");
    await seconds(clock, 1);
    await expect.element(card).toHaveFocus();
    copy.state = "ready";
    await seconds(clock, 2);
    await expect.element(search).toHaveFocus();
    await showUpdate(clock, copy);

    // When
    await tell("changed");
    await seconds(clock, 1);

    // Then
    await expect.element(card).toHaveFocus();
  });

  it("scrolls the card over the page to its end, on its own surface, with text at 200%", async () => {
    // Given the most words there are, in text twice as large (WCAG 2.2, 1.4.4).
    // NOTE: not a low window. React Aria takes one that loses 100 px of height
    // just after a text field had focus for one with an on-screen keyboard, and
    // the dialogs of later tests then wait on a timer before they show (from
    // its source, runAfterKeyboard, not documented).
    doubleTextSize();
    const { clock, copy } = await open(inbox, serve(), phoneSize);
    await showUpdate(clock, copy);
    await tell("changed");
    await clock.advance(longMs);
    await seconds(clock, 2);
    const last = page.getByText(/amplop loads once it's ready\.$/u);
    await expect.element(last).toBeVisible();
    await expect.element(last).not.toBeInViewport({ ratio: 1 });

    const cover = last.element().closest("[data-layer]");
    const surface = cover?.firstElementChild;
    if (!surface) throw new Error("no surface");

    // When
    cover.scrollTo({ top: cover.scrollHeight });

    // Then the card's surface ends where the cover does.
    await expect.element(last).toBeInViewport({ ratio: 1 });
    expect(boxOf(surface).bottom).toBeGreaterThanOrEqual(boxOf(cover).bottom);
  });

  it("shows the card while sign-in opens after the session ended", async () => {
    // Given a session that ends just before the update, so sign-in's guard
    // waits to ask who is signed in.
    const { api, clock, copy, router } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    api.server.once("GET", "/api/v0/sessions/current", () => {
      copy.state = "updating";
      return problem(401, "/api/v0/problems/unauthenticated");
    });

    // When
    void getCurrentSession().catch(() => undefined);
    await seconds(clock, 4);

    // Then
    await expect.element(title("amplop is starting or updating")).toBeVisible();
    api.server.session = undefined;
    copy.state = "ready";
    await seconds(clock, 2);
    await expect.element(title("Sign in to amplop")).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
  });

  it("shows the card in place of the cover's own words once amplop says that it updates", async () => {
    // Given another tab's news while no copy answers.
    const { clock, copy } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    copy.state = "gone";
    await tell("changed");
    const unreached = page.getByText(/^Can't reach amplop to check who's signed in\./u);
    await expect.element(unreached).toBeVisible();

    // When
    copy.state = "updating";
    await seconds(clock, 5);

    // Then
    await expect.element(title("amplop is starting or updating")).toBeVisible();
    await expect.element(unreached).not.toBeInTheDocument();
  });
});

describe("a page loaded while amplop updates", () => {
  it.each([
    { address: inbox, session: memberSession, opens: () => row(2) },
    { address: "/sign-in", session: null, opens: () => title("Sign in to amplop") },
    {
      address: "/forgot-password",
      session: null,
      opens: () => title("Reset your password"),
    },
  ])("shows the card, and then $address", async ({ address, session, opens }) => {
    // Given
    const { clock, copy } = await openFresh(address, serve(session));

    // When
    await seconds(clock, 3);

    // Then the card alone, its title where the keyboard starts.
    const card = title("amplop is starting or updating");
    await expect.element(card).toBeVisible();
    await expect.element(card).toHaveFocus();
    await expect
      .element(
        page.getByText("Keep this tab open, and amplop loads once it's ready.", { exact: true }),
      )
      .toBeVisible();
    expect(page.getByRole("heading").elements()).toHaveLength(1);
    expect(banner().query()).toBeNull();
    copy.state = "ready";
    await seconds(clock, 1);
    await expect.element(opens()).toBeVisible();
    await expect.element(card).not.toBeInTheDocument();
  });

  it.each([
    {
      stage: "takes over 5 minutes",
      state: "updating",
      words: "amplop is taking longer than usual",
      lead: "It's still starting or updating. Ask your administrator to check amplop's log. Keep this tab open, and amplop loads once it's ready.",
    },
    {
      stage: "is not heard of for 5 minutes",
      state: "gone",
      words: "amplop isn't answering",
      lead: "Ask your administrator to check amplop's log. Keep this tab open, and amplop loads once it's ready.",
    },
  ] as const)(
    "says when amplop $stage, and moves focus to the new title",
    async ({ state, words, lead }) => {
      // Given
      const { clock, copy } = await openFresh(inbox);
      await seconds(clock, 3);
      await expect.element(title("amplop is starting or updating")).toHaveFocus();

      // When
      copy.state = state;
      await clock.advance(longMs);
      await seconds(clock, 2);

      // Then
      await expect.element(title(words)).toHaveFocus();
      expect(document.title).toBe(`${words} - amplop`);
      await expect.element(page.getByText(lead, { exact: true })).toBeVisible();
    },
  );
});

/**
 * openNewLabel opens the dialog for a new label, with a name typed.
 */
async function openNewLabel() {
  const opened = await open(inbox);
  await userEvent.click(button("New label"));
  await userEvent.type(page.getByRole("dialog").getByRole("textbox", { name: "Name" }), "Projects");
  return opened;
}

/**
 * openTyped opens the compose window over the Inbox, in a window of size, with
 * a message to send, which the server saves as sent.
 */
async function openTyped(size = fullSize) {
  const api = serve();
  const saved = outgoingMessage({
    status: "sent",
    sentAt: "2026-11-16T08:00:01Z",
    outstanding: false,
  });
  api.server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [] }));
  api.server.on("POST", "/api/v0/outgoing-messages", () => data(saved, 201));
  api.server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(saved));
  const opened = await open("/compose", api, size);
  await userEvent.click(button("Choose an account From"));
  await userEvent.click(page.getByRole("option", { name: "ana@example.com" }));
  await userEvent.type(page.getByRole("textbox", { name: "To" }), "ben@example.com,");
  await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
  return opened;
}

/**
 * openSent opens the compose window over a phone's whole page and sends a
 * message.
 */
async function openSent() {
  const opened = await openTyped(phoneSize);
  await userEvent.click(button("Send"));
  return opened;
}

/**
 * openLoading opens the compose window over a phone's whole page, with no
 * answer yet about the accounts.
 */
function openLoading() {
  const api = serve();
  api.server.on("GET", "/api/v0/connected-accounts", () => new Promise(() => {}));
  return open("/compose", api, phoneSize);
}

/**
 * sent finds the open message once its window says that it was sent.
 */
const sent = () => page.getByRole("region", { name: "Lunch" }).getByText(/^Sent/u);
/**
 * sends returns the messages the server was asked to send.
 */
const sends = (api: MailApi) =>
  api.server.requests.filter(
    (asked) => asked.method === "POST" && asked.path === "/api/v0/outgoing-messages",
  );

describe("a write while amplop updates", () => {
  it("is refused after about 2 seconds, in words that nothing was changed", async () => {
    // Given
    const { api, clock, copy } = await openNewLabel();
    copy.state = "updating";

    // When
    await userEvent.click(button("Create"));
    await seconds(clock, 1);
    await expect.element(button("Creating...")).toBeVisible();
    await seconds(clock, 1);

    // Then, and nothing goes out later.
    await expect.element(page.getByRole("alert")).toMatchTextContent(updatingDetail);
    await expect.element(page.getByRole("alert")).not.toMatchTextContent(/might not/u);
    await expect.element(button("Create")).toBeVisible();
    copy.state = "ready";
    await seconds(clock, 5);
    expect(api.server.requests.filter((asked) => asked.method === "POST")).toEqual([]);
  });

  it("works a second late, with nothing said, when amplop only restarts", async () => {
    // Given
    const { api, clock, copy } = await openTyped();
    copy.state = "updating";
    await userEvent.click(button("Send"));
    await clock.advance(200);

    // When
    copy.state = "ready";
    await seconds(clock, 1);

    // Then
    await expect.element(sent()).toBeVisible();
    expect(sends(api)).toHaveLength(1);
    expect(banner().query()).toBeNull();
  });

  it("says that a message was sent, though the update holds what the page reads next", async () => {
    // Given a Send that amplop answers just before it stops.
    const { api, clock, copy } = await openTyped();
    api.server.once("POST", "/api/v0/outgoing-messages", async (_, earlier) => {
      copy.state = "updating";
      return earlier();
    });

    // When
    await userEvent.click(button("Send"));
    await seconds(clock, 3);

    // Then
    await expect.element(sent()).toBeVisible();
    await expect.element(banner()).toBeVisible();
    expect(button("Sending...").query()).toBeNull();
  });

  it("puts a mail action back, and says why until it is closed", async () => {
    // Given
    const { clock, copy } = await open(inbox);
    await expect.element(row(2)).toBeVisible();
    copy.state = "updating";

    // When
    await userEvent.hover(row(2));
    await userEvent.click(row(2).getByRole("button", { name: "Archive" }));
    await expect.element(row(2)).not.toBeInTheDocument();
    await seconds(clock, 2);

    // Then
    await expect.element(row(2)).toBeVisible();
    await expect.element(page.getByText(updatingDetail)).toBeVisible();
  });
});
