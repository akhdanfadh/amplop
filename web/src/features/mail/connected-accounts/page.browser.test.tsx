import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { RouterProvider } from "@tanstack/react-router";
import type {
  AccountProviders,
  ConnectedAccounts,
  CurrentSession,
  ListedAccount,
  ListedSessions,
  TotpStatus,
} from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { fakeClock } from "@/test/clock";
import { listedAccount, mailApi } from "@/test/mail-api";
import {
  adminSession,
  data,
  fakeServer,
  held,
  memberSession,
  problem,
  type Asked,
  type Server,
} from "@/test/server";
import { twoFrames } from "@/test/wait";
import { doubleTextSize } from "@/test/text-size";
import { themeColor } from "@/test/theme-color";
import { narrowestWidth, railSize } from "@/test/viewport";
import { clockTime, dayDate } from "@/lib/datetime";
import { pageSelector } from "@/lib/focus-home";
import { idleRefresh, syncNowRefresh } from "./sync";

const accepted = 202;
const unauthorized = 401;
const notFound = 404;
const tooManyRequests = 429;
const fault = 500;
const conflict = 409;
const listPath = "/api/v0/connected-accounts";
const syncPath = "/api/v0/connected-accounts/{id}/sync";
const reconnectPath = "/api/v0/connected-accounts/{id}/reconnect";

// What Security, another signed-in page, reads.

const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};
const browsers: ListedSessions = { sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 };

/**
 * Api is the fake server and what it holds: accounts as the list shows
 * them, and syncStopped, whether syncing has stopped on this amplop. A test
 * changes either as another tab or the server would.
 */
type Api = { server: Server; accounts: ListedAccount[]; syncStopped: boolean };

/**
 * api returns a fake server that holds accounts for session, a member's
 * when left out, and offers Gmail unless offered is false. A Check now
 * lands at once, and a disconnect removes its account.
 */
function api(
  accounts: ListedAccount[],
  { offered = true, session = memberSession }: { offered?: boolean; session?: CurrentSession } = {},
): Api {
  const server = fakeServer(session);
  const state: Api = { server, accounts, syncStopped: false };
  const providers: AccountProviders = { offered: offered ? ["gmail"] : [] };
  server.on("GET", "/api/v0/connected-accounts", () => {
    const list: ConnectedAccounts = { accounts: state.accounts, syncStopped: state.syncStopped };
    return data(list);
  });
  server.on("GET", "/api/v0/connected-accounts/providers", () => data(providers));
  server.on("POST", "/api/v0/connected-accounts/{id}/sync", ({ params }) => {
    const id = Number(params.id);
    const before = state.accounts.find((a) => a.id === id);
    // The check lands at once, a minute after the last: the next read
    // shows it.
    const checks = server.requests.filter((asked) => asked.path.endsWith("/sync")).length - 1;
    const checkedAt = new Date(Date.UTC(2026, 10, 16, 9, checks)).toISOString();
    state.accounts = state.accounts.map((a) =>
      a.id === id ? { ...a, sync: { ...a.sync, lastSyncedAt: checkedAt } } : a,
    );
    return data(before?.sync, accepted);
  });
  server.on("DELETE", "/api/v0/connected-accounts/{id}", ({ params }) => {
    const id = Number(params.id);
    const removed = state.accounts.find((a) => a.id === id);
    state.accounts = state.accounts.filter((a) => a.id !== id);
    return removed ? data({ account: removed }) : accountGone();
  });
  server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  server.on("GET", "/api/v0/sessions", () => data(browsers));
  return state;
}

/**
 * accountGone says the account does not exist, as the API does.
 */
const accountGone = () =>
  problem(notFound, "/api/v0/problems/connected-account-not-found", {
    detail: "The account does not exist.",
  });

/**
 * notConfigured says this amplop has no Google client, as the API does.
 */
const notConfigured = () =>
  problem(conflict, "/api/v0/problems/gmail-not-configured", {
    detail: "Gmail is not set up on this amplop.",
  });

/**
 * serverFault is a server fault, as the API words one.
 */
const serverFault = () =>
  problem(fault, "/api/v0/problems/internal-error", {
    detail: "Something went wrong on our side.",
  });

/**
 * refuse answers with status, an ended session's 401 or else a fault, and
 * with reference as the request's, when given.
 */
function refuse(status: number, reference?: string): Response {
  const answer =
    status === unauthorized
      ? problem(unauthorized, "/api/v0/problems/unauthenticated", {
          detail: "Sign in to continue.",
        })
      : serverFault();
  if (reference) answer.headers.set("X-Request-ID", reference);
  return answer;
}

/**
 * sent lists requests as e.g. "GET /api/v0/connected-accounts".
 */
const sent = (requests: Asked[]) =>
  requests.map((request) => `${request.method} ${request.url.pathname}`);

/**
 * holdReads holds the list's reads on server from now until the returned
 * function is called.
 */
function holdReads(server: Server): () => void {
  const reads = held();
  server.on("GET", "/api/v0/connected-accounts", async (_, earlier) => {
    await reads.promise;
    return earlier();
  });
  return reads.resolve;
}

/**
 * open renders the app at path, Connected accounts when left out, its
 * requests answered by server. It waits for Connected accounts' heading
 * unless loaded is false, and returns the router and its query client.
 */
async function open(server: Server, path = "/settings/connected-accounts", loaded = true) {
  const router = await appRouter(path, server);
  await render(<RouterProvider router={router} />);
  const result = { router, client: router.options.context.queryClient };
  if (!loaded) return result;
  await expect
    .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
    .toBeVisible();
  return result;
}

const work = { ...listedAccount(1, "ana@work.example"), name: "Work" };
const home = listedAccount(2, "ana@home.example");
const refused: ListedAccount = {
  ...listedAccount(3, "ana@old.example"),
  status: "needs-reconnect",
  needsReconnectSince: "2026-11-10T09:00:00Z",
  allowedActions: ["reconnect", "rename", "disconnect"],
};

/**
 * checkedSince returns account after a check that ended a minute after its last.
 */
function checkedSince(account: ListedAccount): ListedAccount {
  const last = Date.parse(account.sync.lastSyncedAt!);
  return {
    ...account,
    sync: { ...account.sync, lastSyncedAt: new Date(last + 60_000).toISOString() },
  };
}

/**
 * throttled says that a check was asked for moments ago, as the API does.
 */
const throttled = () =>
  problem(tooManyRequests, "/api/v0/problems/sync-throttled", {
    detail: "Requested moments ago.",
    retryAfter: 12,
  });

/**
 * row returns the row that shows text, e.g. an account's address.
 */
const row = (text: string) => page.getByRole("listitem").filter({ hasText: text });

/**
 * inRow returns the button named exactly name in the row that shows text.
 */
const inRow = (text: string, name: string) => row(text).getByRole("button", { name, exact: true });

/**
 * openAsGmailGoes opens the page with an account to reconnect, and others, and
 * finds Gmail gone at a press of name, which the page then says.
 */
async function openAsGmailGoes(name: string, others: ListedAccount[] = []) {
  const state = api([refused, ...others]);
  const gone = () => {
    state.server.on("GET", `${listPath}/providers`, () => data({ offered: [] }));
    state.accounts = [{ ...refused, allowedActions: ["rename", "disconnect"] }, ...others];
    return notConfigured();
  };
  state.server.on("POST", `${listPath}/google`, gone);
  state.server.on("POST", reconnectPath, gone);
  const { client } = await open(state.server);
  await userEvent.click(page.getByRole("button", { name, exact: true }));
  await expect.element(page.getByText(/hasn't set up Gmail on this amplop/)).toBeVisible();
  return { state, client };
}

describe("Connected accounts", () => {
  it("offers each account the actions the server allows it", async () => {
    await open(api([work, refused]).server);

    await expect.element(inRow("ana@work.example", "Check now")).toBeVisible();
    await expect.element(inRow("ana@old.example", "Reconnect")).toBeVisible();
    expect(inRow("ana@old.example", "Check now").elements()).toHaveLength(0);
    await expect.element(page.getByText("Needs reconnecting")).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Connect Gmail" })).toBeVisible();
  });

  it("says why nothing can be connected while Gmail isn't offered", async () => {
    const unoffered: ListedAccount = { ...work, allowedActions: ["rename", "disconnect"] };
    await open(api([unoffered], { offered: false }).server);

    await expect
      .element(page.getByText(/^Your administrator hasn't set up Gmail on this amplop/))
      .toBeVisible();
    expect(page.getByRole("button", { name: "Connect Gmail" }).elements()).toHaveLength(0);
    expect(page.getByRole("button", { name: /^Check now/ }).elements()).toHaveLength(0);
  });

  it("tells an administrator where Gmail is set up when nothing can be connected", async () => {
    await open(api([], { offered: false, session: adminSession }).server);

    await expect
      .element(page.getByRole("heading", { name: "Gmail can't be connected yet" }))
      .toBeVisible();
    await expect
      .element(page.getByText(/^Add a Google client to this amplop, as the self-hosting guide/))
      .toBeVisible();
    expect(page.getByRole("button", { name: "Connect Gmail" }).elements()).toHaveLength(0);
  });

  it("says how to start when no account is connected", async () => {
    await open(api([]).server);

    await expect
      .element(page.getByRole("heading", { name: "Connect your first account" }))
      .toBeVisible();
    await expect.element(page.getByRole("button", { name: "Connect Gmail" })).toBeVisible();
  });

  it("keeps Check now turning until the list shows the check", async () => {
    const state = api([home]);
    await open(state.server);
    const release = holdReads(state.server);

    await userEvent.click(inRow("ana@home.example", "Check now"));

    await expect.element(inRow("ana@home.example", "Checking...")).toBeVisible();
    release();
    await expect.element(inRow("ana@home.example", "Check now")).toBeVisible();
    expect(sent(state.server.requests)).toContain("POST /api/v0/connected-accounts/2/sync");
  });

  it("gives focus to the pencil when a full sync takes Check now away", async () => {
    // Given
    const state = api([work]);
    const { client } = await open(state.server);
    const check = inRow("ana@work.example", "Check now");
    check.element().focus();
    await expect.element(check).toHaveFocus();

    // When
    state.accounts = [{ ...work, sync: { ...work.sync, status: "running", messagesSoFar: 0 } }];
    await client.refetchQueries();

    // Then
    await expect.element(check).not.toBeInTheDocument();
    await expect
      .element(page.getByRole("button", { name: "Rename ana@work.example" }))
      .toHaveFocus();
  });

  it("says under the account, in words, that a check started moments ago", async () => {
    // Given
    const { server } = api([work, home]);
    server.on("POST", syncPath, throttled);
    await open(server);

    // When
    await userEvent.click(inRow("ana@home.example", "Check now"));

    // Then
    const says = "You checked ana@home.example moments ago. Check again in a few seconds.";
    const answer = row("ana@home.example").getByRole("status");
    await expect.element(answer).toHaveTextContent(says);
    expect(row("ana@work.example").getByRole("status")).toHaveTextContent("");
    // Nothing is wrong (DESIGN.md "Feedback").
    expect(getComputedStyle(page.getByText(says).element()).color).toBe(themeColor("foreground"));
  });

  it("says that a check started moments ago until the list shows a newer outcome", async () => {
    // Given
    const state = api([home]);
    state.server.on("POST", syncPath, throttled);
    const { client } = await open(state.server);
    await userEvent.click(inRow("ana@home.example", "Check now"));
    const says = page.getByText(/^You checked ana@home\.example moments ago/);
    await expect.element(says).toBeVisible();
    // A read that shows no newer one leaves it.
    await client.refetchQueries();
    await expect.element(says).toBeVisible();

    // When
    state.accounts = [checkedSince(home)];
    await client.refetchQueries();

    // Then
    await expect.element(says).not.toBeInTheDocument();
  });

  it("says under the account why a check failed, with its code", async () => {
    // Given
    const { server } = api([work, home]);
    server.on("POST", syncPath, () => refuse(fault, "req-7"));
    await open(server);

    // When
    await userEvent.click(inRow("ana@home.example", "Check now"));

    // Then
    const failure = row("ana@home.example").getByRole("alert");
    await expect
      .element(failure)
      .toHaveTextContent(
        "Something went wrong on our side. The check for new mail in ana@home.example might not have started. Try again.",
      );
    await expect
      .element(row("ana@home.example").getByText("Code for reporting this problem: req-7"))
      .toBeVisible();
    expect(page.getByRole("alert").elements()).toHaveLength(1);
    // Said once: a failure interrupts, and is no status too.
    expect(row("ana@home.example").getByRole("status")).toHaveTextContent("");
  });

  it.each([
    { press: "Check now", path: syncPath, account: work },
    { press: "Reconnect", path: reconnectPath, account: refused },
    { press: "Connect Gmail", path: `${listPath}/google`, account: work },
  ] as const)("shows no code when $press is refused, which says why itself", async (at) => {
    // Given
    const { server } = api([at.account]);
    server.on("POST", at.path, () => {
      const refusal = problem(tooManyRequests, "/api/v0/problems/too-many-requests");
      refusal.headers.set("X-Request-ID", "req-7");
      return refusal;
    });
    await open(server);

    // When
    await userEvent.click(page.getByRole("button", { name: at.press, exact: true }));

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    expect(page.getByText(/^Code for reporting this problem/).query()).toBeNull();
  });

  // Another tab or device can reconnect an account, and Google can stop
  // accepting amplop's access to it at any time.
  it.each([
    { failed: "Check now", goes: "needs reconnecting", reads: [refused], shows: "Reconnect" },
    { failed: "Check now", goes: "is reconnected", reads: [refused, home], shows: "Check now" },
    { failed: "Reconnect", goes: "is reconnected", reads: [home], shows: "Check now" },
    { failed: "Reconnect", goes: "needs it again", reads: [home, refused], shows: "Reconnect" },
  ] as const)(
    "no longer says why $failed failed once the account $goes",
    async ({ failed, reads, shows }) => {
      // Given
      const email = "ana@home.example";
      const as = (account: ListedAccount): ListedAccount => ({ ...account, id: home.id, email });
      const state = api([as(failed === "Check now" ? home : refused)]);
      state.server.on("POST", syncPath, serverFault);
      state.server.on("POST", reconnectPath, serverFault);
      const { client } = await open(state.server);
      await userEvent.click(inRow(email, failed));
      await expect.element(row(email).getByRole("alert")).toBeVisible();
      for (const account of reads.slice(0, -1)) {
        state.accounts = [as(account)];
        // oxlint-disable-next-line no-await-in-loop -- one read after another.
        await client.refetchQueries();
        // oxlint-disable-next-line no-await-in-loop -- and each has drawn.
        await expect.element(inRow(email, failed)).not.toBeInTheDocument();
      }

      // When
      state.accounts = reads.slice(-1).map(as);
      await client.refetchQueries();

      // Then
      await expect.element(inRow(email, shows)).toBeVisible();
      expect(page.getByRole("alert").query()).toBeNull();
    },
  );

  describe.each([
    {
      press: "Check now",
      path: syncPath,
      account: home,
      says: "ana@home.example is no longer connected.",
    },
    {
      press: "Reconnect",
      path: reconnectPath,
      account: refused,
      says: "That account is no longer connected, so it can't be reconnected.",
    },
  ] as const)("once $press finds its account gone", ({ press, path, account, says }) => {
    /**
     * openGone opens the page with an account that another tab disconnected
     * since the list was read. Once press has found that, the list is read
     * again only as the returned reread is called.
     */
    async function openGone(): Promise<() => void> {
      const state = api([work, account]);
      const reread = held();
      state.server.on("POST", path, () => {
        state.accounts = [work];
        state.server.on("GET", listPath, async (_, earlier) => {
          await reread.promise;
          return earlier();
        });
        return accountGone();
      });
      await open(state.server);
      return reread.resolve;
    }

    it("says so at the top, not in the row too, which is about to go", async () => {
      // Given
      await openGone();

      // When
      await userEvent.click(inRow(account.email, press));

      // Then
      const notice = page.getByText(says);
      await expect.element(notice).toBeVisible();
      expect(page.getByRole("region", { name: "Gmail accounts" })).toBeBelow(notice);
      expect(row(account.email).getByRole("alert").query()).toBeNull();
      expect(row(account.email).getByRole("status")).toHaveTextContent("");
    });

    it("takes its row away, and still says so", async () => {
      // Given
      const reread = await openGone();
      await userEvent.click(inRow(account.email, press));
      await expect.element(page.getByText(says)).toBeVisible();

      // When
      reread();

      // Then
      await expect.element(row(account.email)).not.toBeInTheDocument();
      await expect.element(page.getByText(says)).toBeVisible();
    });
  });

  it("no longer says at the top what the last action did as another starts", async () => {
    // Given: a check found that another tab had disconnected the account.
    const state = api([work, home]);
    state.server.once("POST", syncPath, () => {
      state.accounts = [work];
      return accountGone();
    });
    await open(state.server);
    await userEvent.click(inRow(home.email, "Check now"));
    const notice = page.getByText("ana@home.example is no longer connected.");
    await expect.element(notice).toBeVisible();

    // When
    await userEvent.click(inRow(work.email, "Check now"));

    // Then
    await expect.element(notice).not.toBeInTheDocument();
  });

  it("takes why a check failed away as the next check starts", async () => {
    // Given
    const { server } = api([home]);
    server.once("POST", syncPath, serverFault);
    await open(server);
    await userEvent.click(inRow("ana@home.example", "Check now"));
    await expect.element(page.getByRole("alert")).toBeVisible();
    const answered = held();
    server.on("POST", syncPath, async (_, earlier) => {
      await answered.promise;
      return earlier();
    });

    // When
    await userEvent.click(inRow("ana@home.example", "Check now"));

    // Then
    await expect.element(inRow("ana@home.example", "Checking...")).toBeVisible();
    expect(page.getByRole("alert").query()).toBeNull();
    answered.resolve();
  });

  it.each([
    {
      why: "Google stopped accepting it on a day",
      account: refused,
      says: `Google stopped accepting amplop's access to this account on ${dayDate.format(
        new Date(refused.needsReconnectSince!),
      )}. Reconnect and choose the same account.`,
    },
    {
      why: "Google stopped, on no known day",
      account: { ...refused, needsReconnectSince: null },
      says: "Google stopped accepting amplop's access to this account. Reconnect and choose the same account.",
    },
    {
      why: "its saved access can't be read",
      account: { ...refused, status: "token-unreadable" as const, needsReconnectSince: null },
      says: "amplop can no longer use the access it saved for this account. Reconnect and choose the same account.",
    },
  ])("says how to go on with an account when $why", async ({ account, says }) => {
    // When
    await open(api([account]).server);

    // Then
    await expect.element(row(account.email).getByText(says, { exact: true })).toBeVisible();
  });

  it("says under its own account why Reconnect failed", async () => {
    // Given
    const other: ListedAccount = { ...refused, id: 4, email: "bo@old.example" };
    const { server } = api([refused, other]);
    server.on("POST", reconnectPath, () => refuse(fault, "req-7"));
    await open(server);

    // When
    await userEvent.click(inRow(other.email, "Reconnect"));

    // Then
    await expect.element(row(other.email).getByRole("alert")).toBeVisible();
    await expect
      .element(row(other.email).getByText("Code for reporting this problem: req-7"))
      .toBeVisible();
    expect(page.getByRole("alert").elements()).toHaveLength(1);
  });

  it("says under Connect Gmail why that failed", async () => {
    // Given
    const { server } = api([refused]);
    server.on("POST", "/api/v0/connected-accounts/google", () => refuse(fault, "req-8"));
    await open(server);
    const failure = page.getByRole("alert");
    const connect = page.getByRole("button", { name: "Connect Gmail" });

    // When
    await userEvent.click(connect);

    // Then
    await expect.element(page.getByText("Code for reporting this problem: req-8")).toBeVisible();
    expect(failure.elements()).toHaveLength(1);
    expect(failure).toBeBelow(connect);
  });

  it.each([
    { failed: "Connect Gmail", next: "Check now" },
    { failed: "Reconnect", next: "Connect Gmail" },
  ])("no longer says why $failed failed as $next starts", async ({ failed, next }) => {
    // Given
    const { server } = api([home, refused]);
    server.once("POST", "/api/v0/connected-accounts/google", serverFault);
    server.once("POST", reconnectPath, serverFault);
    await open(server);
    await userEvent.click(page.getByRole("button", { name: failed, exact: true }));
    await expect.element(page.getByRole("alert")).toBeVisible();
    const waits = () => held().promise.then(serverFault);
    server.on("POST", syncPath, waits);
    server.on("POST", "/api/v0/connected-accounts/google", waits);

    // When
    await userEvent.click(page.getByRole("button", { name: next, exact: true }));

    // Then
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  // An administrator removed the Google client since the page was read.

  it("says once that Gmail is no longer offered, in place of Connect Gmail", async () => {
    // Given
    const { server } = api([work]);
    server.on("POST", "/api/v0/connected-accounts/google", () => {
      server.on("GET", `${listPath}/providers`, () => data({ offered: [] }));
      return notConfigured();
    });
    await open(server);

    // When
    await userEvent.click(page.getByRole("button", { name: "Connect Gmail" }));

    // Then
    await expect.element(page.getByText(/hasn't set up Gmail on this amplop/)).toBeVisible();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  describe("once Gmail is offered again, after a press found it gone", () => {
    it("no longer says beside Connect Gmail that it isn't set up", async () => {
      // Given
      const { state, client } = await openAsGmailGoes("Connect Gmail");

      // When
      state.server.on("GET", `${listPath}/providers`, () => data({ offered: ["gmail"] }));
      await client.refetchQueries();

      // Then
      await expect.element(page.getByRole("button", { name: "Connect Gmail" })).toBeVisible();
      await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
    });

    it("stays where the member scrolled it", async () => {
      // Given: more accounts than fit, so Connect Gmail is out of sight.
      const { state, client } = await openAsGmailGoes(
        "Connect Gmail",
        Array.from({ length: 10 }, (_, n) =>
          listedAccount(n + 10, `ana${n}@many.example`, 1 + (n % 8)),
        ),
      );
      const box = document.querySelector(pageSelector);
      if (!box) throw new Error("no page");
      expect(box.scrollHeight).toBeGreaterThan(box.clientHeight);
      box.scrollTop = 0;

      // When
      state.server.on("GET", `${listPath}/providers`, () => data({ offered: ["gmail"] }));
      await client.refetchQueries();
      await expect.element(page.getByRole("button", { name: "Connect Gmail" })).toBeInTheDocument();

      // Then
      await twoFrames();
      expect(box.scrollTop).toBe(0);
    });

    it("no longer says beside Reconnect that it isn't set up, with nothing pressed", async () => {
      // Given
      const clock = fakeClock();
      const { state } = await openAsGmailGoes("Reconnect");
      await expect.element(inRow(refused.email, "Reconnect")).not.toBeInTheDocument();

      // When: the page reads its accounts again by itself, not the providers.
      state.accounts = [refused];
      await clock.advance(idleRefresh);

      // Then
      await expect.element(inRow(refused.email, "Reconnect")).toBeVisible();
      await expect.element(row(refused.email).getByRole("alert")).not.toBeInTheDocument();
    });
  });

  it.each([
    {
      press: "Connect Gmail",
      offered: true,
      learns: "no longer offered",
      shows: () => page.getByText(/hasn't set up Gmail on this amplop/),
    },
    {
      press: "Reconnect",
      offered: false,
      learns: "offered again",
      shows: () => page.getByRole("button", { name: "Connect Gmail" }),
    },
  ])(
    "still goes to Google for a $press when it learns meanwhile that Gmail is $learns",
    async ({ press, offered, shows }) => {
      // Given: the accounts and the providers are read apart, so Reconnect can
      // be back before the page knows that Gmail is offered.
      onTestFinished(() => {
        window.location.hash = "";
      });
      const state = api([refused], { offered });
      const start = held();
      const toGoogle = async () => {
        await start.promise;
        return data({ url: new URL("#to-google", window.location.href).href });
      };
      state.server.on("POST", `${listPath}/google`, toGoogle);
      state.server.on("POST", reconnectPath, toGoogle);
      const { client } = await open(state.server);
      await userEvent.click(page.getByRole("button", { name: press, exact: true }));

      // When
      const now: AccountProviders = { offered: offered ? [] : ["gmail"] };
      state.server.on("GET", `${listPath}/providers`, () => data(now));
      await client.refetchQueries();
      await expect.element(shows()).toBeVisible();
      start.resolve();

      // Then
      await expect.poll(() => window.location.hash).toBe("#to-google");
    },
  );

  it("takes Reconnect away, with its reason left, once Gmail is no longer offered", async () => {
    // Given
    const state = api([refused]);
    state.server.on("POST", reconnectPath, () => {
      state.server.on("GET", `${listPath}/providers`, () => data({ offered: [] }));
      state.accounts = [{ ...refused, allowedActions: ["rename", "disconnect"] }];
      return notConfigured();
    });
    await open(state.server);

    // When
    await userEvent.click(inRow(refused.email, "Reconnect"));

    // Then: the failure first, since Reconnect has other words while it runs.
    const failure = row(refused.email).getByRole("alert");
    await expect.element(failure).toBeVisible();
    await expect.element(inRow(refused.email, "Reconnect")).not.toBeInTheDocument();
    // Both reads are in, the providers' too, and the page has acted on them.
    await expect.element(page.getByText(/hasn't set up Gmail on this amplop/)).toBeVisible();
    await twoFrames();
    await expect.element(failure).toBeVisible();
  });

  // The session-end rule answers the 401 too, with the banner
  // (AGENTS.md "Reading and writing data").
  it.each([
    {
      press: "Check now",
      path: syncPath,
      account: home,
      says: "Couldn't check ana@home.example for mail. Sign in to continue.",
    },
    { press: "Reconnect", path: reconnectPath, account: refused, says: "Sign in to continue." },
    {
      press: "Connect Gmail",
      path: "/api/v0/connected-accounts/google",
      account: undefined,
      says: "Sign in to continue.",
    },
  ] as const)(
    "says where $press was pressed that the session ended, on a page kept for an unsent message",
    async ({ press, path, account, says }) => {
      // Given
      const { server } = mailApi([], [home, refused]);
      server.on("POST", path, () => refuse(unauthorized));
      const { router } = await open(server, "/compose", false);
      await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
      await router.navigate({ to: "/settings/connected-accounts" });
      const pressed = account
        ? inRow(account.email, press)
        : page.getByRole("button", { name: press });
      await expect.element(pressed).toBeVisible();

      // When
      await userEvent.click(pressed);

      // Then
      const failure = (account ? row(account.email) : page).getByRole("alert");
      await expect.element(failure).toHaveTextContent(says);
      expect(failure).toBeBelow(pressed);
      await expect.element(page.getByRole("region", { name: "Signed out" })).toBeVisible();
    },
  );

  // DESIGN.md "Buttons": it destroys what amplop saved.
  it("shows Disconnect alone in the colour of what destroys", async () => {
    // When
    await open(api([home]).server);

    // Then
    const colour = (name: string) =>
      getComputedStyle(inRow("ana@home.example", name).element()).color;
    await expect.element(inRow("ana@home.example", "Disconnect")).toBeVisible();
    expect(colour("Disconnect")).toBe(themeColor("destructive"));
    expect(colour("Check now")).not.toBe(themeColor("destructive"));
  });

  it("puts a row's buttons under its words, each described by the account's name", async () => {
    // When: named, since an address is read in parts (DESIGN.md "Known limits").
    await open(api([work, { ...refused, name: "Old" }]).server);

    // Then
    for (const [account, name, press] of [
      [work.email, "Work", "Check now"],
      [work.email, "Work", "Disconnect"],
      [refused.email, "Old", "Reconnect"],
      [refused.email, "Old", "Disconnect"],
    ] as const) {
      const button = inRow(account, press);
      // oxlint-disable-next-line no-await-in-loop -- one button at a time.
      await expect.element(button).toHaveAccessibleDescription(name);
      expect(button).toBeBelow(row(account).getByText(/^Up to date|^Google stopped/));
    }
  });

  // WCAG 2.2, 1.4.10: nothing scrolls sideways in the narrowest window.
  it("fits the narrowest window with large text, with a check that failed on another day", async () => {
    // Given
    await page.viewport(narrowestWidth, railSize.height);
    doubleTextSize();
    const failed: ListedAccount = {
      ...home,
      sync: {
        ...home.sync,
        failure: "provider",
        failedAt: "2026-11-12T22:32:00Z",
        lastSyncedAt: "2026-11-11T22:41:00Z",
      },
    };

    // When
    await open(api([failed, refused]).server);

    // Then
    await expect.element(page.getByText(/12 Nov 2026/)).toBeInTheDocument();
    // The box the frame scrolls the page in, not the document, which never does.
    const box = document.querySelector("[data-slot=page]");
    if (!box) throw new Error("no page");
    expect(box).not.toScrollSideways();
  });

  it("renames in place, then gives focus back to the pencil", async () => {
    await open(api([work]).server);
    const pencil = page.getByRole("button", { name: "Rename ana@work.example" });

    await userEvent.click(pencil);
    await expect.element(page.getByRole("textbox", { name: /^Name/ })).toHaveFocus();
    // The row still says which account it is, by the address a rename
    // never changes.
    await expect
      .element(page.getByRole("listitem").getByText("ana@work.example").first())
      .toBeInTheDocument();
    expect(page.getByRole("listitem").getByText("Work", { exact: true }).elements()).toHaveLength(
      0,
    );
    await userEvent.keyboard("{Escape}");

    await expect.element(pencil).toHaveFocus();
    expect(page.getByRole("textbox").elements()).toHaveLength(0);
  });

  it.each([
    ["Save", "Work mail"],
    ["Cancel", "Work"],
  ])("gives focus back to the pencil after %s in the name's form", async (button, name) => {
    // Given
    const { server } = api([home, work]);
    server.on("PATCH", "/api/v0/connected-accounts/{id}", () =>
      data({ account: { ...work, name: "Work mail" } }),
    );
    await open(server);
    const pencil = page.getByRole("button", { name: "Rename ana@work.example" });
    pencil.element().focus();
    await userEvent.keyboard("{Enter}");
    await userEvent.fill(page.getByRole("textbox", { name: /^Name/ }), "Work mail");

    // When
    page.getByRole("button", { name: button }).element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("listitem").getByText(name, { exact: true })).toBeVisible();
    await expect.element(pencil).toHaveFocus();
  });

  it("shows an account's name form without its status and buttons", async () => {
    // Given
    await open(api([home, work]).server);
    const pencil = page.getByRole("button", { name: "Rename ana@work.example" });
    const status = (email: string) => row(email).getByText(/^Up to date/);
    await expect.element(status(work.email)).toBeVisible();

    // When
    await userEvent.click(pencil);

    // Then
    await expect.element(page.getByRole("textbox", { name: /^Name/ })).toBeVisible();
    const buttons = row(work.email).getByRole("button").elements();
    expect(buttons.map((button) => button.textContent)).toEqual(["Save", "Cancel"]);
    expect(status(work.email).query()).toBeNull();
    // The other account keeps its own.
    expect(inRow(home.email, "Check now")).toBeVisible();
    expect(inRow(home.email, "Disconnect")).toBeVisible();
    expect(status(home.email)).toBeVisible();
  });

  it("shows an account's status and buttons again as its name form closes", async () => {
    // Given
    await open(api([work]).server);
    await userEvent.click(page.getByRole("button", { name: "Rename ana@work.example" }));
    await expect.element(inRow(work.email, "Check now")).not.toBeInTheDocument();

    // When
    await userEvent.click(inRow(work.email, "Cancel"));

    // Then
    await expect.element(inRow(work.email, "Check now")).toBeVisible();
    expect(inRow(work.email, "Disconnect")).toBeVisible();
    expect(row(work.email).getByText(/^Up to date/)).toBeVisible();
  });

  it("has its heading at the left of the accounts on a computer", async () => {
    // When
    await open(api([home]).server);

    // Then
    await expect.element(row(home.email)).toBeVisible();
    expect(page.getByRole("heading", { name: "Gmail accounts" })).toBeLeftOf(row(home.email));
  });

  it.each([
    { what: "a check", failure: null, says: "Up to date, checked at {checked}." },
    {
      what: "a failed check, and the last that worked,",
      failure: "provider",
      says: "Couldn't get mail from Gmail at {failed}. amplop will try again. Your mail here is up to date as of {checked}.",
    },
  ] as const)("says when $what was today by the time alone", async ({ failure, says }) => {
    // Given
    fakeClock();
    vi.setSystemTime("2026-12-28T12:00:00Z");
    const [lastSyncedAt, failedAt] = ["2026-12-28T11:41:00Z", "2026-12-28T11:52:00Z"];
    const sync = { ...home.sync, lastSyncedAt, failure, failedAt: failure && failedAt };

    // When
    await open(api([{ ...home, sync }]).server);

    // Then
    const words = says
      .replace("{checked}", clockTime.format(new Date(lastSyncedAt)))
      .replace("{failed}", clockTime.format(new Date(failedAt)));
    await expect.element(row(home.email).getByText(words, { exact: true })).toBeVisible();
  });

  it("says under the open name form why a check that already ran failed", async () => {
    // Given
    const { server } = api([work]);
    const answered = held();
    server.on("POST", syncPath, async () => {
      await answered.promise;
      return serverFault();
    });
    await open(server);
    await userEvent.click(inRow(work.email, "Check now"));
    await expect.element(inRow(work.email, "Checking...")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Rename ana@work.example" }));
    const name = page.getByRole("textbox", { name: /^Name/ });
    await expect.element(name).toBeVisible();

    // When
    answered.resolve();

    // Then
    const failure = row(work.email).getByRole("alert");
    await expect.element(failure).toBeVisible();
    expect(failure).toBeBelow(inRow(work.email, "Cancel"));
    expect(name).toBeVisible();
  });

  it("gives focus back to Disconnect when the question is cancelled", async () => {
    // Given
    const { server } = api([work, home]);
    await open(server);
    inRow("ana@home.example", "Disconnect").element().focus();
    await userEvent.keyboard("{Enter}");

    // When
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Cancel" }));

    // Then
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    await expect.element(inRow("ana@home.example", "Disconnect")).toHaveFocus();
  });

  it("disconnects after asking, then moves focus to the next account", async () => {
    const state = api([work, home]);
    await open(state.server);

    await userEvent.click(inRow("ana@work.example", "Disconnect"));
    const dialog = page.getByRole("alertdialog");
    await expect.element(dialog).toHaveAccessibleName("Disconnect Work?");
    await expect.element(dialog.getByRole("button", { name: "Cancel" })).toHaveFocus();
    await userEvent.click(dialog.getByRole("button", { name: "Disconnect Work" }));

    await expect
      .poll(() => sent(state.server.requests))
      .toContain("DELETE /api/v0/connected-accounts/1");
    await expect.element(page.getByText("Work is disconnected.")).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "Rename ana@home.example" }))
      .toHaveFocus();
    expect(state.accounts.map((a) => a.id)).toEqual([2]);
  });

  it("moves focus to the section's heading when the last account goes while Gmail isn't offered", async () => {
    // No other row and no Connect Gmail are left to take focus.
    const unoffered: ListedAccount = { ...work, allowedActions: ["rename", "disconnect"] };
    await open(api([unoffered], { offered: false }).server);

    await userEvent.click(inRow("ana@work.example", "Disconnect"));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Disconnect Work" }),
    );

    await expect.element(page.getByText("Work is disconnected.")).toBeVisible();
    await expect.element(page.getByRole("heading", { name: "Gmail accounts" })).toHaveFocus();
  });

  it("says an account was already disconnected when the server no longer has it", async () => {
    const state = api([work]);
    // Another tab disconnected it since the list was read: the server
    // removes it and says it was not there.
    state.server.on("DELETE", "/api/v0/connected-accounts/{id}", async (_, earlier) => {
      await earlier();
      return accountGone();
    });
    await open(state.server);

    await userEvent.click(inRow("ana@work.example", "Disconnect"));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Disconnect Work" }),
    );

    await expect.element(page.getByText("Work was already disconnected.")).toBeVisible();
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Connect Gmail" })).toHaveFocus();
  });

  it("reports Google's return as a problem to fix, and drops it from the address", async () => {
    const { router } = await open(
      api([]).server,
      "/settings/connected-accounts?outcome=gmail-not-granted",
    );

    await expect
      .element(page.getByRole("alert").getByText(/access to Gmail was left unticked/))
      .toBeVisible();
    expect(router.state.location.search).toEqual({});
  });

  it("keeps the list and says so when a refresh fails", async () => {
    const state = api([home]);
    const { client } = await open(state.server);
    state.server.on("GET", "/api/v0/connected-accounts", serverFault);

    void client.refetchQueries();

    await expect
      .element(page.getByRole("alert").getByText(/^Couldn't refresh this page/))
      .toBeVisible();
    await expect.element(inRow("ana@home.example", "Check now")).toBeVisible();
  });

  it("gives the failed refresh's reference, not the ended session's, on a page kept signed out", async () => {
    // Given an unsent message, which keeps the page once the session ends.
    const { server } = mailApi([], [home]);
    const { router, client } = await open(server, "/compose", false);
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    await router.navigate({ to: "/settings/connected-accounts" });
    await expect.element(inRow("ana@home.example", "Check now")).toBeVisible();
    server.on("GET", listPath, () => refuse(unauthorized, "ended-reference"));
    server.on("GET", `${listPath}/providers`, () => refuse(fault, "fault-reference"));

    // When
    void client.refetchQueries();

    // Then
    const failure = page.getByRole("alert").filter({ hasText: "Couldn't refresh this page" });
    await expect.element(failure).toBeVisible();
    await expect.element(failure.getByText("fault-reference")).toBeVisible();
    await expect.element(page.getByRole("region", { name: "Signed out" })).toBeVisible();
    expect(page.getByText("ended-reference").query()).toBeNull();
  });

  it.each([
    ["the list faults, then the session ends", fault, unauthorized],
    ["the session ends, then the list faults", unauthorized, fault],
  ])("opens sign-in when one read ends the session: %s", async (_, list, providers) => {
    const answered = held();
    const frameRead = held();
    const { server } = api([home]);
    // The frame's own read of the list, once it draws, waits.
    server.on("GET", "/api/v0/connected-accounts", async () => {
      await frameRead.promise;
      return refuse(unauthorized);
    });
    server.once("GET", "/api/v0/connected-accounts", () => refuse(list));
    server.on("GET", "/api/v0/connected-accounts/providers", async () => {
      await answered.promise;
      return refuse(providers);
    });
    const opening = open(server, "/settings/connected-accounts", false);
    // The providers answer once the list has.
    await expect.poll(() => sent(server.requests)).toContain(`GET ${listPath}`);
    answered.resolve();
    const { router } = await opening;

    // The page says the session ended, not that a read failed.
    await expect.element(page.getByRole("heading", { name: "You're signed out" })).toBeVisible();
    await expect
      .element(page.getByRole("link", { name: "Sign in" }))
      .toHaveAttribute("href", "/sign-in?redirect=%2Fsettings%2Fconnected-accounts");

    // The frame's read finds the session ended too, on a page that has
    // drawn, so the rule opens sign-in.
    server.session = undefined;
    frameRead.resolve();
    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/settings/connected-accounts" });
  });

  it("keeps Check now's newer list when the request's own answer comes later", async () => {
    const answered = held();
    const { server } = api([home]);
    // The server checks at once, and its answer waits.
    server.on("POST", "/api/v0/connected-accounts/{id}/sync", async (_, earlier) => {
      const answer = await earlier();
      await answered.promise;
      return answer;
    });
    const { client } = await open(server);
    await expect.element(page.getByText(/13 Nov 2026/)).toBeVisible();

    await userEvent.click(inRow("ana@home.example", "Check now"));
    await expect.poll(() => sent(server.requests)).toContain(`POST ${listPath}/2/sync`);
    // A read after the check lands first; later reads fail, so nothing
    // would put the newer time back.
    await client.refetchQueries();
    await expect.element(page.getByText(/13 Nov 2026/)).not.toBeInTheDocument();
    server.on("GET", "/api/v0/connected-accounts", serverFault);
    answered.resolve();

    await expect.element(inRow("ana@home.example", "Check now")).toBeVisible();
    expect(page.getByText(/13 Nov 2026/).elements()).toHaveLength(0);
  });

  it("stops waiting for a check after 30 seconds", async () => {
    const clock = fakeClock();
    const { server } = api([home]);
    await open(server);
    // The list never shows the check.
    const release = holdReads(server);

    await userEvent.click(inRow("ana@home.example", "Check now"));
    await expect.element(inRow("ana@home.example", "Checking...")).toBeVisible();
    await clock.advance(syncNowRefresh);

    await expect.element(inRow("ana@home.example", "Check now")).toBeVisible();
    release();
  });

  it("says how much mail a first sync has copied so far", async () => {
    const copying: ListedAccount = {
      ...home,
      sync: { ...home.sync, status: "running", lastSyncedAt: null, messagesSoFar: 120 },
    };

    await open(api([copying]).server);

    await expect.element(page.getByText(/120 messages so far/)).toBeVisible();
  });

  it("waits the whole 30 seconds for a check that soon follows another", async () => {
    const clock = fakeClock();
    const { server } = api([home]);
    await open(server);
    const check = inRow("ana@home.example", "Check now");
    await userEvent.click(check);
    await expect.element(page.getByText(/13 Nov 2026/)).not.toBeInTheDocument();
    await expect.element(check).toBeVisible();
    const leftOfFirst = 10_000;
    await clock.advance(syncNowRefresh - leftOfFirst);
    // The list never shows the second check.
    const release = holdReads(server);
    await userEvent.click(check);
    const checking = inRow("ana@home.example", "Checking...");
    await expect.element(checking).toBeVisible();

    // Past the first check's 30 seconds.
    await clock.advance(leftOfFirst);

    expect(checking.elements()).toHaveLength(1);
    await clock.advance(syncNowRefresh - leftOfFirst);
    await expect.element(check).toBeVisible();
    release();
  });

  it("says when the providers can't be refreshed, and reads them again", async () => {
    const { server } = api([home]);
    const { client } = await open(server);
    // The next read fails, and those after it answer.
    server.once("GET", "/api/v0/connected-accounts/providers", serverFault);

    void client.refetchQueries();
    const failure = page.getByRole("alert");
    await expect.element(failure.getByText(/^Couldn't refresh this page/)).toBeVisible();
    await userEvent.click(failure.getByRole("button", { name: "Try again" }));

    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
    expect(
      sent(server.requests).filter((request) => request === `GET ${listPath}/providers`),
    ).toHaveLength(3);
  });

  it.each([
    { read: "the accounts", path: listPath },
    { read: "the providers", path: `${listPath}/providers` },
  ] as const)("keeps focus on Try again while it reads $read again", async ({ path }) => {
    // Given
    const { server } = api([home]);
    const { client } = await open(server);
    server.on("GET", path, serverFault);
    await client.refetchQueries();
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();
    const read = held();
    server.on("GET", path, async (_, earlier) => {
      await read.promise;
      return earlier();
    });

    // When
    retry.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
    read.resolve();
    await expect.element(retry).toHaveFocus();
  });

  it("shows a failed disconnect in its dialog, where pressing again retries", async () => {
    const { server } = api([work]);
    server.once("DELETE", "/api/v0/connected-accounts/{id}", serverFault);
    await open(server);

    await userEvent.click(inRow("ana@work.example", "Disconnect"));
    const dialog = page.getByRole("alertdialog");
    await userEvent.click(dialog.getByRole("button", { name: "Disconnect Work" }));
    await expect.element(dialog.getByRole("alert")).toHaveTextContent(
      // A fault may have come after the account went, so it is unknown.
      "Something went wrong on our side. Work might still be connected. Try again.",
    );
    await userEvent.keyboard("{Enter}");

    await expect.element(page.getByText("Work is disconnected.")).toBeVisible();
    await expect.element(dialog).not.toBeInTheDocument();
  });

  it.each([
    {
      what: "a code for a fault",
      answer: () => problem(500, "/api/v0/problems/internal-error"),
      codes: 1,
    },
    {
      what: "no code for a refusal, which says itself what to do",
      answer: () => problem(429, "/api/v0/problems/too-many-requests", { retryAfter: 600 }),
      codes: 0,
    },
  ])("shows $what when a disconnect fails", async ({ answer, codes }) => {
    // Given
    const { server } = api([work]);
    server.on("DELETE", "/api/v0/connected-accounts/{id}", () => {
      const failed = answer();
      failed.headers.set("X-Request-ID", "req-7");
      return failed;
    });
    await open(server);
    await userEvent.click(inRow("ana@work.example", "Disconnect"));
    const dialog = page.getByRole("alertdialog");

    // When
    await userEvent.click(dialog.getByRole("button", { name: "Disconnect Work" }));

    // Then
    await expect.element(dialog.getByRole("alert")).toBeVisible();
    expect(dialog.getByText(/^Code for reporting this problem/).elements()).toHaveLength(codes);
  });

  it("keeps a long account's name inside the disconnect dialog", async () => {
    const long = listedAccount(
      4,
      "bartholomew.fitzgerald-wisniewska@northwind-industries-holdings.example.com",
    );
    // Wide enough for the dialog's buttons to sit side by side, where a
    // long label would push past its edge.
    await page.viewport(railSize.width, railSize.height);
    await open(api([long]).server);

    await userEvent.click(inRow(long.email, "Disconnect"));
    const dialog = page.getByRole("alertdialog");
    await expect.element(dialog).toBeVisible();

    for (const button of dialog.getByRole("button").all())
      // oxlint-disable-next-line no-await-in-loop -- one button at a time.
      await expect.element(button).toBeInside(dialog);
    await expect
      .element(dialog.getByRole("heading"))
      .toHaveTextContent(`Disconnect ${long.email}?`);
  });

  it("holds the dialog while a disconnect is under way", async () => {
    const answered = held();
    const { server } = api([work]);
    // The server disconnects at once, and its answer waits.
    server.on("DELETE", "/api/v0/connected-accounts/{id}", async (_, earlier) => {
      const answer = await earlier();
      await answered.promise;
      return answer;
    });
    await open(server);

    await userEvent.click(inRow("ana@work.example", "Disconnect"));
    const dialog = page.getByRole("alertdialog");
    await userEvent.click(dialog.getByRole("button", { name: "Disconnect Work" }));

    await expect.element(dialog.getByRole("button", { name: "Cancel" })).toBeDisabled();
    await expect.element(dialog.getByText("Disconnecting...")).toBeVisible();
    await userEvent.keyboard("{Escape}");
    await expect.element(dialog).toBeVisible();
    answered.resolve();
    await expect.element(dialog).not.toBeInTheDocument();
  });

  it("reads the whole list again after a disconnect", async () => {
    const state = api([work, home]);
    await open(state.server);
    // The read after the disconnect waits; meanwhile another tab names the
    // other account.
    const release = holdReads(state.server);

    await userEvent.click(inRow("ana@work.example", "Disconnect"));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Disconnect Work" }),
    );
    await expect.element(page.getByText("Work is disconnected.")).toBeVisible();
    state.accounts = [{ ...home, name: "Home" }];
    release();

    await expect
      .element(page.getByRole("listitem").getByText("Home", { exact: true }))
      .toBeVisible();
  });
});

describe("the sync banner", () => {
  it("says syncing stopped, and who can fix it", async () => {
    const state = api([home]);
    state.syncStopped = true;
    await open(state.server);

    await expect
      .element(
        page.getByText(/stopped getting new mail for every account\. Ask your administrator\./),
      )
      .toBeVisible();
  });

  it("tells an administrator where to look", async () => {
    const state = api([home], { session: adminSession });
    state.syncStopped = true;
    await open(state.server);

    await expect.element(page.getByText(/Check that its worker is running\./)).toBeVisible();
  });

  it("follows a stop and a recovery on any signed-in page", async () => {
    const clock = fakeClock();
    const state = api([home]);
    await open(state.server, "/settings/security", false);
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    const banner = page.getByText(/stopped getting new mail/);

    // In a live region, so a screen reader announces it (DESIGN.md
    // "Banners").
    const landmark = page.getByRole("status").getByRole("region", { name: "Mail sync stopped" });
    await expect.element(landmark).not.toBeInTheDocument();

    state.syncStopped = true;
    await clock.advance(idleRefresh);
    await expect.element(banner).toBeVisible();
    // A landmark only while it shows.
    await expect.element(landmark).toBeVisible();
    state.syncStopped = false;
    await clock.advance(idleRefresh);

    await expect.element(banner).not.toBeInTheDocument();
    await expect.element(landmark).not.toBeInTheDocument();
  });
});
