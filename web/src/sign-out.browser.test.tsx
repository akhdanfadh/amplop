import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { clearAccountData } from "@/api/account-data";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { TotpStatus, WaitingBackupCodes } from "@/api/generated/model";
import { firstLoadHiddenMs } from "@/components/route-states";
import { unreadMs } from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { showError, showNotice } from "@/components/ui/toast";
import { answerMs, asksAfterMs, useSignOut } from "@/features/identity/auth/use-sign-out";
import { codes, toCodes, toQr } from "@/features/identity/totp/test/helpers";
import { runAction } from "@/features/mail/conversations/actions";
import { mailData, refreshNewest } from "@/features/mail/conversations/mail-data";
import { recordAsked, silent } from "@/features/mail/conversations/test/open-mail";
import { appRouter } from "@/test/app-router";
import { fakeClock, seconds, type Clock } from "@/test/clock";
import { boxOfWords } from "@/test/layout";
import { conversation, listedAccount, mailApi, message, type MailApi } from "@/test/mail-api";
import { ownSignOut } from "@/test/own-sign-out";
import {
  adminSession,
  atGateway,
  copyThatUpdates,
  data,
  gatewayLogin,
  held,
  holdReads,
  keepSilent,
  lose,
  memberSession,
  noCopy,
  problem,
  updatingDetail,
} from "@/test/server";
import { fullSize, narrowestWidth, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import { wordsShown } from "@/test/words-shown";

// The tests of what every Sign out of this browser does (useSignOut), through
// the app's own pages. What a session that ends by itself does is in
// session-end.browser.test.tsx.

const created = 201;
const noContent = 204;
const forbidden = 403;
const current = "/api/v0/sessions/current";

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
const waitingCodes: WaitingBackupCodes = {
  backupCodes: codes,
  token: "codes-token",
  expiresAt: "2026-11-02T10:15:00Z",
};

const inbox = "/mail/inbox";
const security = "/settings/security";
const row = conversation(1);

let api: MailApi;

/**
 * open renders the app at address for the member of session, over one
 * conversation and one account, with two-factor authentication as twoFactor,
 * and returns its router. Sign out ends the session.
 */
async function open(
  address: string,
  { size = fullSize, session = memberSession, twoFactor = twoFactorOff } = {},
) {
  await page.viewport(size.width, size.height);
  api = mailApi([row], [listedAccount(1, "ana@example.com")]);
  api.server.session = session;
  api.messages[row.id] = [message(row)];
  api.server.on("GET", "/api/v0/totp", () => data(twoFactor));
  api.server.on("GET", "/api/v0/sessions", () =>
    data({ sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
  );
  api.server.on("DELETE", current, () => {
    api.signedOut = true;
    return new Response(null, { status: noContent });
  });
  const router = await appRouter(address, api.server);
  await render(<RouterProvider router={router} />);
  return router;
}

type Router = Awaited<ReturnType<typeof open>>;

const button = (name: string) => page.getByRole("button", { name, exact: true });
const subject = () => page.getByRole("textbox", { name: "Subject" });
const menu = () => page.getByRole("dialog", { name: "Member menu" });
const question = () => page.getByRole("alertdialog", { name: /^Sign out/ });
const banner = () => page.getByRole("region", { name: "Signed out" });
const stillSignedIn = () => page.getByText(/^You're still signed in/);

/**
 * openWithUnsent renders the app as open does, with an unsent message in the
 * compose window.
 */
async function openWithUnsent(options?: Parameters<typeof open>[1]): Promise<Router> {
  const router = await open("/compose", options);
  await userEvent.type(subject(), "Lunch");
  return router;
}

/**
 * discardUnsent discards the message in the open compose window.
 */
async function discardUnsent(): Promise<void> {
  await userEvent.click(button("Discard"));
  await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Discard" }));
  await expect.element(subject()).not.toBeInTheDocument();
}

/**
 * pressInMenu presses Sign out in the member menu.
 */
async function pressInMenu(): Promise<void> {
  await userEvent.click(button("ana@example.com"));
  await userEvent.click(menu().getByRole("button", { name: "Sign out" }));
}

/**
 * confirm presses Sign out in the question about unsent work.
 */
async function confirm(): Promise<void> {
  await userEvent.click(question().getByRole("button", { name: "Sign out" }));
}

/**
 * loseSignOut loses the answer to the next Sign out, which ends the session
 * first when it reached the server.
 */
function loseSignOut(reached: "ends-session" | "changes-nothing"): void {
  api.server.once("DELETE", current, () => {
    if (reached === "ends-session") api.signedOut = true;
    return lose();
  });
}

/**
 * holdSignOut keeps back the next Sign out's answer until the test resolves
 * the promise holder it returns; the answer is then answer's.
 */
function holdSignOut(answer: () => Response) {
  const answered = held();
  api.server.once("DELETE", current, async () => {
    await answered.promise;
    return answer();
  });
  return answered;
}

/**
 * refused is amplop's refusal of a Sign out, with its reason.
 */
const refused = () => problem(forbidden, "about:blank", { detail: "Not now." });

/**
 * anotherTab opens another tab of this browser, and returns the news it hears
 * from then on.
 */
function anotherTab(): unknown[] {
  const otherTab = new BroadcastChannel("amplop-account");
  const news: unknown[] = [];
  otherTab.addEventListener("message", (event) => news.push(event.data));
  onTestFinished(() => otherTab.close());
  return news;
}

/**
 * expectSignedOut waits for sign-in as every Sign out opens it: with no word
 * that the session ended, no page to return to, and no failure.
 */
async function expectSignedOut(router: Router): Promise<void> {
  await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
  expect(router.state.location.pathname).toBe("/sign-in");
  expect(router.state.location.search).toEqual({});
  expect(page.getByText("You've been signed out. Sign in to continue.").query()).toBeNull();
  expect(button("Try again").query()).toBeNull();
}

describe("a Sign out whose answer is lost", () => {
  it.each([
    { over: "nothing unsent", start: () => open(inbox), signOut: pressInMenu },
    {
      over: "an unsent message",
      start: () => openWithUnsent(),
      signOut: () => pressInMenu().then(confirm),
    },
  ])(
    "ends as any other over $over, once the session turns out to have ended",
    async ({ start, signOut }) => {
      // Given
      const router = await start();
      const news = anotherTab();
      loseSignOut("ends-session");

      // When
      await signOut();

      // Then
      await expectSignedOut(router);
      await expect.poll(() => news).toEqual(["signed-out"]);
    },
  );

  it.each([
    {
      when: "the session is still there",
      before: () => loseSignOut("changes-nothing"),
      title: "You're still signed in",
      why: /^amplop couldn't sign you out\./,
    },
    {
      when: "the look at the session fails too",
      before: () => {
        loseSignOut("ends-session");
        atGateway("GET", current, lose);
      },
      title: "You might still be signed in",
      why: /^Can't reach amplop\. On a shared computer/,
    },
    {
      when: "the browser is offline",
      before: () => {
        onlineManager.setOnline(false);
        loseSignOut("changes-nothing");
        api.server.once("GET", current, lose);
      },
      title: "You might still be signed in",
      why: /^You're offline\. On a shared computer/,
    },
    {
      when: "amplop refused it, with a reason",
      before: () => api.server.once("DELETE", current, refused),
      title: "You're still signed in",
      why: "Not now.",
    },
  ])("says why it failed when $when", async ({ before, title, why }) => {
    // Given
    await open(inbox);
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
    before();

    // When
    await pressInMenu();

    // Then
    await expect.element(page.getByText(title, { exact: true })).toBeVisible();
    await expect.element(page.getByText(why)).toBeVisible();
  });

  it("is not taken for done when a proxy, not amplop, answers the look with a 401", async () => {
    // Given
    const router = await open(inbox);
    loseSignOut("changes-nothing");
    atGateway("GET", current, gatewayLogin);

    // When
    await pressInMenu();

    // Then
    await expect.element(page.getByText("You might still be signed in")).toBeVisible();
    expect(router.state.location.pathname).toBe(inbox);
  });

  it("looks the session up too when a proxy, not amplop, refused it", async () => {
    // Given
    await open(inbox);
    atGateway("DELETE", current, gatewayLogin);

    // When
    await pressInMenu();

    // Then
    await expect.element(page.getByText(/^amplop couldn't sign you out\./)).toBeVisible();
  });

  it("does not wait for a read of the session sent before it, whose answer is old", async () => {
    // Given a read that found the member signed in, its answer on its way.
    const router = await open(security);
    await expect.element(ownSignOut()).toBeEnabled();
    const late = held();
    const asked = held();
    api.server.once("GET", current, async (_, earlier) => {
      const before = await earlier();
      asked.resolve();
      await late.promise;
      return before;
    });
    void router.options.context.queryClient.refetchQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });
    await asked.promise;
    loseSignOut("ends-session");

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
    late.resolve();
  });
});

describe("a Sign out while amplop updates", () => {
  it("says after about 2 seconds that the member is still signed in, and is not sent later", async () => {
    // Given
    const clock = fakeClock();
    const router = await open(inbox);
    const copy = copyThatUpdates("updating");

    // When
    await pressInMenu();
    await seconds(clock, 2);

    // Then
    await expect.element(stillSignedIn()).toBeVisible();
    await expect.element(page.getByText(updatingDetail)).toBeVisible();
    copy.state = "ready";
    await seconds(clock, 5);
    expect(api.signedOut).toBe(false);
    expect(router.state.location.pathname).toBe(inbox);
  });

  it("waits no longer than that to say that a lost one might not have worked", async () => {
    // Given a Sign out that ends the session as the old copy stops.
    const clock = fakeClock();
    await open(inbox);
    const copy = copyThatUpdates();
    api.server.once("DELETE", current, () => {
      api.signedOut = true;
      copy.state = "updating";
      return noCopy();
    });

    // When
    await pressInMenu();
    await seconds(clock, 3);

    // Then
    await expect
      .element(page.getByText("You might still be signed in", { exact: true }))
      .toBeVisible();
    await expect.element(page.getByText("Signing out...")).not.toBeInTheDocument();
  });
});

describe("a Sign out", () => {
  it("leaves only once the member's last mail change is on its way", async () => {
    // Given: two changes, the first held and the second never answered, and Sign
    // out pressed after them.
    const router = await open(inbox);
    const asked: string[] = [];
    const first = held();
    api.server.on("POST", "/api/v0/conversations/actions", async (_, act) => {
      asked.push("change");
      if (asked.length > 1) return new Promise<Response>(() => {});
      await first.promise;
      return act();
    });
    api.server.on("DELETE", current, (_, signOut) => {
      asked.push("sign-out");
      return signOut();
    });
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
    const client = router.options.context.queryClient;
    const mail = { client, ...mailData(client) };
    void Promise.allSettled([
      runAction(mail, { action: "star", ids: [row.id] }),
      runAction(mail, { action: "archive", ids: [row.id] }),
    ]);
    await pressInMenu();
    await expect.element(menu().getByRole("button", { name: "Signing out..." })).toBeVisible();

    // When
    first.resolve();

    // Then
    await expectSignedOut(router);
    expect(asked).toEqual(["change", "change", "sign-out"]);
  });

  it("leaves though a mail change before the last one ran out of time", async () => {
    // Given
    const clock = fakeClock();
    const router = await open(inbox);
    const asked = recordAsked(api, [silent]);
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
    const client = router.options.context.queryClient;
    const mail = { client, ...mailData(client) };
    const changes = Promise.allSettled([
      runAction(mail, { action: "star", ids: [row.id] }),
      runAction(mail, { action: "archive", ids: [row.id] }),
    ]);
    await pressInMenu();

    // When
    await seconds(clock, 16);
    await changes;

    // Then
    await expectSignedOut(router);
    expect(asked).toEqual(["star Subject 1"]);
  });

  it("sends a request that outlives the page, so a tab closed at once still signs out", async () => {
    // Given
    const router = await open(inbox);

    // When
    await pressInMenu();

    // Then the browser is told so: a test can't close its own page and go on.
    await expectSignedOut(router);
    const sent = vi
      .mocked(globalThis.fetch)
      .mock.calls.filter(([, init]) => init?.method === "DELETE");
    expect(sent.map(([, init]) => init?.keepalive)).toEqual([true]);
  });

  it("puts sign-in in the place of the member's page, so Back does not lead to it", async () => {
    // Given
    const router = await open(inbox);
    const before = router.history.length;

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
    expect(router.history.length).toBe(before);
  });

  it("signs out again a member who signed in again in this tab, which has sign-in's code", async () => {
    // Given
    const router = await open(inbox);
    await pressInMenu();
    await expectSignedOut(router);
    api.server.on("POST", "/api/v0/sessions", () => {
      api.signedOut = false;
      return data({ step: "complete" }, created);
    });
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
    await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
    await userEvent.click(button("Sign in"));

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
  });

  it("opens sign-in, with no error left unhandled, when its code can't load ahead", async () => {
    // Given
    const router = await open(inbox);
    const unhandled: unknown[] = [];
    const hear = (event: PromiseRejectionEvent) => {
      event.preventDefault();
      unhandled.push(event.reason);
    };
    window.addEventListener("unhandledrejection", hear);
    onTestFinished(() => window.removeEventListener("unhandledrejection", hear));
    // Set by hand: Vitest listens to the promise a spy returns, so its
    // rejection would count as handled.
    router.loadRouteChunk = () => Promise.reject(new Error("No code."));

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
    await twoFrames();
    expect(unhandled).toEqual([]);
  });

  it.each([
    {
      page: "the Inbox",
      address: inbox,
      reads: ["/api/v0/conversations", "/api/v0/places"],
    },
    {
      page: "a conversation",
      address: `${inbox}/${row.id}`,
      reads: ["/api/v0/conversations", "/api/v0/conversations/{id}", "/api/v0/places"],
    },
    { page: "Security", address: security, reads: ["/api/v0/sessions", "/api/v0/totp"] },
  ] as const)(
    "leaves nothing of the member from reads still on their way on $page",
    async ({ address, reads }) => {
      // Given a page read whole, whose every read is on its way again, each
      // answer already the member's.
      const router = await open(address);
      const client = router.options.context.queryClient;
      await expect.element(button("ana@example.com")).toBeVisible();
      await expect.poll(() => client.isFetching()).toBe(0);
      const answers = held();
      // Those of every signed-in page, then the page's own.
      const paths = [current, "/api/v0/connected-accounts", ...reads] as const;
      const onTheirWay = new Set<string>();
      for (const path of paths)
        api.server.on("GET", path, async (_, earlier) => {
          const answer = await earlier();
          if (api.signedOut) return answer;
          onTheirWay.add(path);
          await answers.promise;
          return answer;
        });
      void client.refetchQueries({ type: "active" });
      await expect.poll(() => onTheirWay.size).toBe(paths.length);

      // When the member signs out, and the answers come once sign-in shows.
      await pressInMenu();
      await expectSignedOut(router);
      answers.resolve();
      await expect.poll(() => client.isFetching()).toBe(0);

      // Then no data of the member's is on the page or kept.
      const kept = JSON.stringify(
        client
          .getQueryCache()
          .getAll()
          .map((query) => query.state.data ?? null),
      );
      expect(kept).not.toMatch(/ana@example\.com|Subject 1/);
      expect(document.body.textContent).not.toMatch(/ana@example\.com|Subject 1/);
    },
  );
});

/**
 * failOnSecurity opens Security, where a Sign out from the menu, with its
 * toast, and then one from the page have failed.
 */
async function failOnSecurity(): Promise<void> {
  await open(security);
  api.server.once("DELETE", current, refused);
  await pressInMenu();
  await expect.element(button("Try again")).toBeVisible();
  api.server.once("DELETE", current, refused);
  await userEvent.click(ownSignOut());
  await expect.element(page.getByRole("main").getByRole("alert")).toBeVisible();
}

/**
 * signOutsSent counts the Sign outs the server has got.
 */
const signOutsSent = () => api.server.requests.filter(({ method }) => method === "DELETE").length;

const overChanges = () => page.getByRole("alertdialog", { name: /mail changes are done/ });

/**
 * takePresses has the question open on the page take presses (unreadMs).
 */
async function takePresses(clock: Clock): Promise<void> {
  await expect.element(question()).toBeVisible();
  await clock.advance(0);
  await clock.advance(unreadMs);
}

/**
 * How many mail changes startOverChanges has wait.
 */
const changesWaiting = 8;

/**
 * startOverChanges opens the app by start and has changesWaiting mail changes
 * wait, as a bulk action's do, each of which amplop takes takesMs for. The clock
 * is fake. sent returns how many amplop got, and signedOutAt when it got a Sign
 * out, by that clock.
 */
async function startOverChanges({
  start = () => open(inbox),
  takesMs = 7_000,
}: { start?: () => Promise<Router>; takesMs?: number } = {}) {
  const clock = fakeClock();
  const router = await start();
  let sent = 0;
  let signedOutAt: number | undefined;
  api.server.on("POST", "/api/v0/conversations/actions", async (_, act) => {
    sent += 1;
    await new Promise<void>((done) => setTimeout(done, takesMs));
    return act();
  });
  api.server.on("DELETE", current, (_, signOut) => {
    signedOutAt = Date.now();
    return signOut();
  });
  const { queryClient: client } = router.options.context;
  const mail = { client, ...mailData(client) };
  void Promise.allSettled(
    Array.from({ length: changesWaiting }, (_, n) =>
      runAction(mail, { action: n % 2 === 0 ? "star" : "unstar", ids: [row.id] }),
    ),
  );
  return { clock, router, sent: () => sent, signedOutAt: () => signedOutAt };
}

/**
 * askOverChanges starts as startOverChanges does, presses Sign out, and returns
 * once it asks and takes presses.
 */
async function askOverChanges(options?: Parameters<typeof startOverChanges>[0]) {
  const started = await startOverChanges(options);
  await pressInMenu();
  const pressedAt = Date.now();
  await seconds(started.clock, asksAfterMs / 1_000);
  await expect.element(overChanges()).toBeVisible();
  await takePresses(started.clock);
  return { ...started, pressedAt };
}

/**
 * SignOutPart is a part of a page that signs out at Leave, and hears by onAsk
 * that a question opens.
 */
function SignOutPart({ onAsk }: { onAsk: () => void }) {
  const signOut = useSignOut({ onAsk });
  return (
    <>
      <Button onPress={() => void signOut.press()}>Leave</Button>
      {signOut.question}
    </>
  );
}

describe("a Sign out behind slow mail changes", () => {
  it("asks nothing at first", async () => {
    // Given
    const { clock } = await startOverChanges();
    await pressInMenu();

    // When
    await seconds(clock, asksAfterMs / 1_000 - 1);

    // Then
    expect(question().query()).toBeNull();
    expect(menu().getByRole("button", { name: "Signing out..." }).element()).toBeVisible();
  });

  it.each([
    { on: "a wide window", start: () => open(inbox) },
    {
      on: "a phone",
      start: async () => {
        const router = await open(inbox, { size: phoneSize });
        await userEvent.click(button("Open sidebar"));
        return router;
      },
    },
  ])("asks once it has waited a while, in the menu's place, on $on", async ({ start }) => {
    // Given
    const { clock } = await startOverChanges({ start });
    await pressInMenu();

    // When
    await seconds(clock, asksAfterMs / 1_000);

    // Then
    await expect.element(overChanges()).toBeVisible();
    await expect
      .element(overChanges().getByRole("button", { name: "Stay signed in" }))
      .toHaveFocus();
    await expect.element(menu()).not.toBeInTheDocument();
  });

  it("counts down to its end", async () => {
    // Given
    const { clock } = await askOverChanges();

    // When
    await seconds(clock, answerMs / 1_000 - 17);

    // Then
    await expect.element(overChanges().getByText(/in 17 seconds\.$/)).toBeVisible();
  });

  it("goes by itself when nobody answers", async () => {
    // Given
    const { clock, router, pressedAt, sent, signedOutAt } = await askOverChanges();

    // When
    await seconds(clock, answerMs / 1_000);

    // Then
    await expectSignedOut(router);
    expect(signedOutAt()).toBe(pressedAt + asksAfterMs + answerMs);
    expect(sent()).toBeLessThan(changesWaiting);
  });

  it("has focus on what says that it goes, as it goes by itself", async () => {
    // Given
    const { clock } = await askOverChanges();
    const answered = holdSignOut(refused);

    // When
    await seconds(clock, answerMs / 1_000);

    // Then
    await expect
      .element(overChanges().getByRole("button", { name: "Signing out..." }))
      .toHaveFocus();
    answered.resolve();
  });

  it("gives focus back to the menu's button when amplop refuses one that went by itself", async () => {
    // Given
    const { clock } = await askOverChanges();
    const answered = holdSignOut(refused);
    await seconds(clock, answerMs / 1_000);
    await expect
      .element(overChanges().getByRole("button", { name: "Signing out..." }))
      .toBeVisible();

    // When
    answered.resolve();

    // Then
    await expect.element(overChanges()).not.toBeInTheDocument();
    await expect.element(button("ana@example.com")).toHaveFocus();
  });

  it("goes as soon as the last change is on its way, also while it asks", async () => {
    // Given: the last is sent some 7 seconds after the press.
    const { clock, router, sent, signedOutAt, pressedAt } = await askOverChanges({
      takesMs: 1_000,
    });

    // When
    await seconds(clock, 6);

    // Then
    await expectSignedOut(router);
    expect(sent()).toBe(changesWaiting);
    expect(signedOutAt()).toBeLessThan(pressedAt + asksAfterMs + answerMs);
  });

  it("goes at once at Sign out now, and sends no more of them", async () => {
    // Given
    const { clock, router, sent } = await askOverChanges();
    const before = sent();

    // When
    await userEvent.click(overChanges().getByRole("button", { name: "Sign out now" }));

    // Then
    await expectSignedOut(router);
    await seconds(clock, 10);
    expect(sent()).toBe(before);
  });

  it("can't be called back once Sign out now is pressed", async () => {
    // Given
    await askOverChanges();
    const answered = holdSignOut(refused);

    // When
    await userEvent.click(overChanges().getByRole("button", { name: "Sign out now" }));

    // Then
    await expect
      .element(overChanges().getByRole("button", { name: "Signing out..." }))
      .toBeVisible();
    await expect
      .element(overChanges().getByRole("button", { name: "Stay signed in" }))
      .toBeDisabled();
    answered.resolve();
  });

  it("costs none of them when amplop refuses it", async () => {
    // Given
    const { clock, sent } = await askOverChanges({ takesMs: 1_000 });
    api.server.once("DELETE", current, refused);

    // When
    await userEvent.click(overChanges().getByRole("button", { name: "Sign out now" }));

    // Then
    await expect.element(stillSignedIn()).toBeVisible();
    await expect.element(overChanges()).not.toBeInTheDocument();
    await seconds(clock, 8);
    expect(sent()).toBe(changesWaiting);
  });

  it("ends when the member stays, and costs none of them", async () => {
    // Given
    const { clock, sent, signedOutAt } = await askOverChanges({ takesMs: 1_000 });

    // When
    await userEvent.click(overChanges().getByRole("button", { name: "Stay signed in" }));

    // Then
    await expect.element(overChanges()).not.toBeInTheDocument();
    await expect.element(button("ana@example.com")).toHaveFocus();
    await seconds(clock, (asksAfterMs + answerMs) / 1_000);
    expect(sent()).toBe(changesWaiting);
    expect(signedOutAt()).toBeUndefined();
  });

  it("keeps its question while it fades, as the member stays", async () => {
    // Given
    await askOverChanges();
    const words = overChanges().element().textContent;
    const seen = new Set<string | null>();
    let closing = 0;
    const watch = new MutationObserver(() => {
      const dialog = question().query();
      if (!dialog) return;
      seen.add(dialog.textContent);
      if (dialog.closest("[data-exiting]")) closing += 1;
    });
    watch.observe(document.body, {
      attributes: true,
      characterData: true,
      childList: true,
      subtree: true,
    });
    onTestFinished(() => watch.disconnect());

    // When
    await userEvent.click(overChanges().getByRole("button", { name: "Stay signed in" }));

    // Then
    await expect.element(overChanges()).not.toBeInTheDocument();
    expect(closing).toBeGreaterThan(0);
    expect([...seen]).toEqual([words]);
  });

  it("can be pressed again after the member stayed", async () => {
    // Given
    const { clock, router } = await askOverChanges({ takesMs: 1_000 });
    await userEvent.click(overChanges().getByRole("button", { name: "Stay signed in" }));
    await expect.element(overChanges()).not.toBeInTheDocument();
    await seconds(clock, 8);

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
  });

  it("leaves the next question its own words after the member stayed", async () => {
    // Given
    const { clock } = await askOverChanges();
    await userEvent.click(overChanges().getByRole("button", { name: "Stay signed in" }));
    await expect.element(overChanges()).not.toBeInTheDocument();
    await userEvent.click(button("Compose"));
    await userEvent.type(subject(), "Lunch");
    await pressInMenu();
    await expect.element(question().getByRole("button", { name: "Keep writing" })).toBeVisible();

    // When
    await seconds(clock, 2);

    // Then
    expect(question().getByRole("button", { name: "Keep writing" }).query()).not.toBeNull();
    expect(overChanges().query()).toBeNull();
  });

  it("keeps the member signed in at a second Enter after the question about unsent work", async () => {
    // Given
    const { clock, signedOutAt } = await startOverChanges({ start: openWithUnsent });
    await pressInMenu();
    await takePresses(clock);
    await confirm();
    await seconds(clock, asksAfterMs / 1_000);
    await expect.element(overChanges()).toBeVisible();
    await takePresses(clock);

    // When
    await userEvent.keyboard("{Enter}");

    // Then: neither question is left.
    await expect.element(question()).not.toBeInTheDocument();
    expect(signedOutAt()).toBeUndefined();
    await expect.element(subject()).toHaveValue("Lunch");
  });

  it("takes a failed Sign out's toast off the page while its Try again asks", async () => {
    // Given
    const { clock } = await startOverChanges({
      start: async () => {
        const router = await open(inbox);
        api.server.once("DELETE", current, refused);
        await pressInMenu();
        await expect.element(stillSignedIn()).toBeVisible();
        return router;
      },
    });
    await userEvent.click(button("Try again"));

    // When
    await seconds(clock, asksAfterMs / 1_000);

    // Then
    await expect.element(overChanges()).toBeVisible();
    expect(stillSignedIn().query()?.checkVisibility() ?? false).toBe(false);
  });

  it("tells the part that asked of its question once, however long it stands", async () => {
    // Given: a part of the test's own, in a toast of the app's.
    const onAsk = vi.fn<() => void>();
    const { clock } = await startOverChanges();
    showNotice(() => <SignOutPart onAsk={onAsk} />);
    await userEvent.click(button("Leave"));

    // When
    await seconds(clock, asksAfterMs / 1_000 + 5);

    // Then
    await expect.element(overChanges()).toBeVisible();
    expect(onAsk).toHaveBeenCalledTimes(1);
  });

  it("goes at the same time once the page that asked has gone", async () => {
    // Given
    const { clock, router, signedOutAt } = await startOverChanges({ start: () => open(security) });
    await userEvent.click(ownSignOut());
    const pressedAt = Date.now();
    await router.navigate({ href: inbox });
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();

    // When
    await seconds(clock, (asksAfterMs + answerMs) / 1_000);

    // Then
    await expectSignedOut(router);
    expect(signedOutAt()).toBe(pressedAt + asksAfterMs + answerMs);
  });

  it.each([
    { when: "before it asks", after: 1 },
    { when: "while it asks", after: asksAfterMs / 1_000 + 1 },
  ])("goes at the same time when the computer's clock is set back $when", async ({ after }) => {
    // Given
    const { clock, router } = await startOverChanges();
    await pressInMenu();
    await seconds(clock, after);
    vi.setSystemTime(Date.now() - 3_600_000);

    // When
    await seconds(clock, (asksAfterMs + answerMs) / 1_000 - after);

    // Then
    await expectSignedOut(router);
  });

  it("goes at once as a computer wakes that slept past its end", async () => {
    // Given: an hour asleep, in which no timer ran.
    const { clock, router, sent } = await startOverChanges();
    await pressInMenu();
    await seconds(clock, 1);
    vi.setSystemTime(Date.now() + 3_600_000);

    // When
    await seconds(clock, 1);

    // Then
    await expectSignedOut(router);
    expect(sent()).toBe(1);
  });
});

describe("the page after a Sign out that worked", () => {
  it.each([
    { from: "the member menu", start: () => open(inbox), signOut: pressInMenu },
    {
      from: "the question over an unsent message",
      start: () => openWithUnsent(),
      signOut: () => pressInMenu().then(confirm),
    },
    {
      // Over backup codes, which the page under its question shows.
      from: "a failed one's toast",
      start: async () => {
        const router = await open("/settings/security/two-factor");
        await showSetupCodes();
        api.server.once("DELETE", current, refused);
        await pressInMenu();
        await confirm();
        await expect.element(button("Try again")).toBeVisible();
        await expect.element(question()).not.toBeInTheDocument();
        return router;
      },
      signOut: async () => {
        await userEvent.click(button("Try again"));
        await confirm();
      },
    },
    {
      from: "Security",
      start: async () => {
        const router = await open(security);
        await expect.element(ownSignOut()).toBeEnabled();
        return router;
      },
      signOut: () => userEvent.click(ownSignOut()),
    },
    {
      from: "the two-factor setup card",
      start: () => open("/two-factor-setup", { session: { ...adminSession, totpRequired: true } }),
      signOut: () => userEvent.click(button("Not now? Sign out")),
    },
  ])(
    "never shows again before sign-in, whatever amplop still answers, from $from",
    async ({ start, signOut }) => {
      // Given a Sign out on its way, and amplop silent on who is signed in.
      const router = await start();
      const answer = holdSignOut(() => {
        api.signedOut = true;
        return new Response(null, { status: noContent });
      });
      keepSilent(current);
      await signOut();
      await expect.element(button("Signing out...")).toBeVisible();
      const shown = wordsShown();

      // When
      answer.resolve();

      // Then each thing shown says that it waits, or is sign-in.
      await expectSignedOut(router);
      expect(
        shown.filter(
          (words) => !/^$|^Loading\.\.\.$|Signing out\.\.\.|Sign in to amplop/.test(words),
        ),
      ).toEqual([]);
    },
  );

  it("gives way to Loading..., hidden at first as on a first load, while sign-in still opens", async () => {
    // Given sign-in's page not here yet.
    const router = await open(inbox);
    // The guard asks nothing after a Sign out, so no answer of the server's can
    // hold sign-in back.
    const opens = held();
    vi.spyOn(router.routesById["/_auth/sign-in"].options, "beforeLoad").mockImplementation(
      () => opens.promise,
    );

    // When
    await pressInMenu();

    // Then
    const loading = page.getByText("Loading...");
    await expect.element(loading).toBeInTheDocument();
    expect(loading.element().getAnimations()[0]?.effect?.getTiming().delay).toBe(firstLoadHiddenMs);
    expect(button("ana@example.com").query()).toBeNull();
    opens.resolve();
    await expectSignedOut(router);
  });
});

describe("Back while sign-in opens after a Sign out", () => {
  it("leaves plain sign-in, with no way back to the member's pages, and tells the other tabs no more", async () => {
    // Given Security, opened from the Inbox, and sign-in's page not here yet.
    const router = await open(inbox);
    await router.navigate({ to: security });
    await expect.element(ownSignOut()).toBeEnabled();
    const news = anotherTab();
    // The guard asks nothing after a Sign out, so no answer of the server's can
    // hold sign-in back.
    const opens = held();
    const guard = vi
      .spyOn(router.routesById["/_auth/sign-in"].options, "beforeLoad")
      .mockImplementation(() => opens.promise);
    await userEvent.click(ownSignOut());
    await expect.poll(() => guard.mock.calls.length).toBe(1);

    // When the Inbox's guard finds that nobody is signed in.
    router.history.back();
    await expect.poll(() => guard.mock.calls.length).toBe(2);
    opens.resolve();

    // Then
    await expectSignedOut(router);
    // A last message, heard in the order sent, comes after no other.
    clearAccountData(router.options.context.queryClient, "signed-out");
    await expect.poll(() => news.length).toBeGreaterThan(1);
    expect(news).toEqual(["signed-out", "signed-out"]);
  });
});

describe("a Sign out after one that failed", () => {
  it("says nothing of that failure on the page while it waits", async () => {
    // Given
    await failOnSecurity();
    const answered = holdSignOut(refused);

    // When
    await userEvent.click(ownSignOut());

    // Then
    await expect.element(button("Signing out...")).toBeVisible();
    expect(page.getByRole("main").getByRole("alert").query()).toBeNull();
    answered.resolve();
  });

  it("is sent once, also when the toast's Try again is pressed while it waits", async () => {
    // Given
    await failOnSecurity();
    const before = signOutsSent();
    const answered = holdSignOut(refused);
    await userEvent.click(ownSignOut());
    await expect.element(button("Signing out...")).toBeVisible();

    // When
    await userEvent.click(button("Try again"));
    await twoFrames();

    // Then
    expect(signOutsSent()).toBe(before + 1);
    answered.resolve();
  });
});

describe("the member menu", () => {
  it.each([
    { when: "at rest", words: "Sign out", press: async () => {} },
    {
      when: "while it waits",
      words: "Signing out...",
      press: () => userEvent.click(menu().getByRole("button", { name: "Sign out" })),
    },
  ])("starts Sign out where Settings starts, $when", async ({ words, press }) => {
    // Given
    await open(inbox);
    const answered = holdSignOut(refused);
    await userEvent.click(button("ana@example.com"));

    // When
    await press();

    // Then
    await expect.element(menu().getByRole("button", { name: words })).toBeVisible();
    await expect.poll(() => boxOfWords(words)).toLineUpWith(() => boxOfWords("Settings"), "left");
    answered.resolve();
  });

  it("closes on Escape while no Sign out waits", async () => {
    // Given
    await open(inbox);
    await userEvent.click(button("ana@example.com"));
    await expect.element(menu()).toBeVisible();

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.element(menu()).not.toBeInTheDocument();
  });
});

describe("the member menu while a Sign out waits", () => {
  it("says so in its row, and opens no other page", async () => {
    // Given
    const router = await open(inbox);
    const answered = holdSignOut(refused);

    // When
    await pressInMenu();

    // Then
    await expect.element(menu().getByRole("button", { name: "Signing out..." })).toBeVisible();
    await expect.element(menu().getByText("Settings")).toHaveAttribute("aria-disabled", "true");
    // Its words start where the menu's others do.
    expect(boxOfWords("Signing out...")).toLineUpWith(boxOfWords("Settings"), "left");
    expect(router.state.location.pathname).toBe(inbox);
    answered.resolve();
  });

  // One attempt each: a press on its button would open a menu again that
  // Escape had closed.
  it.each([
    { how: "Escape", close: () => userEvent.keyboard("{Escape}") },
    {
      how: "a press outside",
      close: () => userEvent.click(document.body, { position: { x: 700, y: 400 }, force: true }),
    },
    {
      how: "a press on its own button",
      close: () => userEvent.click(button("ana@example.com"), { force: true }),
    },
  ])("stays open after $how", async ({ close }) => {
    // Given
    await open(inbox);
    const answered = holdSignOut(refused);
    await pressInMenu();
    const waiting = menu().getByRole("button", { name: "Signing out..." });
    await expect.element(waiting).toBeVisible();

    // When
    await close();
    await twoFrames();

    // Then it is not on its way out either, which its button tells first.
    expect(button("ana@example.com").element()).toHaveAttribute("aria-expanded", "true");
    expect(waiting.element()).toBeVisible();
    answered.resolve();
  });

  it("closes once it failed, focus on its button, and the toast alone says why", async () => {
    // Given
    await open(inbox);
    const answered = holdSignOut(refused);
    await pressInMenu();
    await expect.element(menu().getByRole("button", { name: "Signing out..." })).toBeVisible();

    // When
    answered.resolve();

    // Then
    await expect.element(menu()).not.toBeInTheDocument();
    await expect.element(button("ana@example.com")).toHaveFocus();
    expect(stillSignedIn().elements()).toHaveLength(1);
  });

  it("shows a Sign out Security started too", async () => {
    // Given
    await open(security);
    const answered = holdSignOut(refused);
    await userEvent.click(ownSignOut());

    // When
    await userEvent.click(button("ana@example.com"));

    // Then
    await expect.element(menu().getByRole("button", { name: "Signing out..." })).toBeVisible();
    answered.resolve();
  });
});

/**
 * typeReply opens the reply on the conversation's page and types in it.
 */
async function typeReply(): Promise<void> {
  await userEvent.click(button("Reply").last());
  await userEvent.type(page.getByRole("textbox", { name: "Message" }), "See you at nine.");
}

/**
 * sendReply types a reply and sends it, and the answer never comes.
 */
async function sendReply(): Promise<void> {
  api.server.on("POST", "/api/v0/messages/{id}/replies", () => held().promise.then(lose));
  await typeReply();
  await userEvent.click(button("Send"));
  await expect.element(button("Sending...")).toBeVisible();
}

/**
 * sendMessage writes a message in the compose window and sends it, and the
 * answer never comes.
 */
async function sendMessage(): Promise<void> {
  api.server.on("POST", "/api/v0/outgoing-messages", () => held().promise.then(lose));
  await userEvent.type(page.getByRole("textbox", { name: "To" }), "bo@example.com,");
  await userEvent.click(page.getByRole("button", { name: /From/ }));
  await userEvent.click(page.getByRole("option", { name: /ana@example\.com/ }));
  await userEvent.click(button("Send"));
  await expect.element(button("Sending...")).toBeVisible();
}

/**
 * openSystemEmailForm changes a value in the system email form.
 */
async function openSystemEmailForm(): Promise<void> {
  await userEvent.click(button("Edit settings"));
  await userEvent.fill(page.getByRole("textbox", { name: "From address" }), "bo@example.com");
}

/**
 * showSetupCodes sets two-factor authentication up to its backup codes.
 */
async function showSetupCodes(): Promise<void> {
  api.server.on("POST", "/api/v0/totp", () =>
    data(
      { secret: "JBSWY3DPEHPK3PXP", uri: "otpauth://totp/amplop?secret=JBSWY3DPEHPK3PXP" },
      created,
    ),
  );
  api.server.on("POST", "/api/v0/totp/enrollment/code", () => data(waitingCodes));
  await toQr();
  await toCodes();
}

/**
 * showReplacementCodes replaces the backup codes, up to seeing the new ones.
 */
async function showReplacementCodes(): Promise<void> {
  api.server.on("POST", "/api/v0/totp/backup-codes", () => data(waitingCodes));
  await userEvent.click(button("Replace backup codes"));
  await userEvent.keyboard("123456");
  await userEvent.click(button("Continue"));
  await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
}

/**
 * loseSavedCodes says the backup codes of a setup are saved, and loses the
 * answer, with that of every status read after it.
 */
async function loseSavedCodes(): Promise<void> {
  await showSetupCodes();
  api.server.on("POST", "/api/v0/totp/enrollment/finish", () => {
    api.server.on("GET", "/api/v0/totp", () => lose());
    return lose();
  });
  await userEvent.click(button("I've saved these codes"));
  await expect.element(page.getByText(/This might not have worked\./)).toBeVisible();
}

/**
 * lookOfSignOut returns the colours of Sign out in the question the member
 * menu's Sign out asks, which the member then answers with stay.
 */
async function lookOfSignOut(stay: string): Promise<{ backgroundColor: string; color: string }> {
  await pressInMenu();
  const { backgroundColor, color } = getComputedStyle(
    question().getByRole("button", { name: "Sign out" }).element(),
  );
  await userEvent.click(question().getByRole("button", { name: stay }));
  await expect.element(question()).not.toBeInTheDocument();
  return { backgroundColor, color };
}

describe("Sign out over unsent work", () => {
  it.each([
    {
      work: "a typed reply",
      address: `${inbox}/${row.id}`,
      options: {},
      hold: typeReply,
      title: "Sign out and discard your reply?",
      stay: "Keep writing",
    },
    {
      work: "changed system email settings",
      address: "/settings/system-email",
      options: { session: adminSession },
      hold: openSystemEmailForm,
      title: "Sign out and discard your changes?",
      stay: "Keep editing",
    },
    {
      work: "the backup codes of a setup",
      address: "/settings/security/two-factor",
      options: {},
      hold: showSetupCodes,
      title: "Sign out before two-factor authentication is on?",
      stay: "Stay",
    },
    {
      work: "new backup codes",
      address: "/settings/security/two-factor",
      options: { twoFactor: twoFactorOn },
      hold: showReplacementCodes,
      title: "Sign out without activating the new codes?",
      stay: "Stay",
    },
    {
      work: "a message in the compose window",
      address: "/compose",
      options: {},
      hold: () => userEvent.type(subject(), "Lunch"),
      title: "Sign out and discard your message?",
      stay: "Keep writing",
    },
    {
      work: "a reply being saved",
      address: `${inbox}/${row.id}`,
      options: {},
      hold: sendReply,
      title: "Sign out while sending?",
      stay: "Stay",
    },
    {
      work: "a message being saved",
      address: "/compose",
      options: {},
      hold: sendMessage,
      title: "Sign out while sending?",
      stay: "Stay",
    },
    {
      work: "backup codes that might be on",
      address: "/settings/security/two-factor",
      options: {},
      hold: loseSavedCodes,
      title: "Sign out without knowing if two-factor authentication is on?",
      stay: "Stay",
    },
  ])("asks first about $work", async ({ address, options, hold, title, stay }) => {
    // Given
    await open(address, options);
    await hold();

    // When
    await pressInMenu();

    // Then
    const asked = page.getByRole("alertdialog", { name: title });
    await expect.element(asked.getByRole("button", { name: stay })).toBeVisible();
    expect(api.server.requests.some(({ method }) => method === "DELETE")).toBe(false);
  });

  it("signs out past the page's own leave warning once the member chose to", async () => {
    // Given a typed reply, and a Sign out first thought better of.
    const router = await open(`${inbox}/${row.id}`);
    await typeReply();
    await pressInMenu();
    await userEvent.click(question().getByRole("button", { name: "Keep writing" }));
    await expect.element(question()).not.toBeInTheDocument();

    // When
    await pressInMenu();
    await confirm();

    // Then
    await expectSignedOut(router);
  });

  it("asks nothing about work that is done with", async () => {
    // Given a message typed, then discarded.
    const router = await openWithUnsent();
    await discardUnsent();

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
  });

  it("asks nothing over a compose window with nothing in it", async () => {
    // Given
    const router = await open("/compose");
    await expect.element(subject()).toBeVisible();

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
  });

  it("asks nothing over an open form with nothing changed", async () => {
    // Given
    const router = await open("/settings/system-email", { session: adminSession });
    await userEvent.click(button("Edit settings"));
    await expect.element(page.getByRole("textbox", { name: "From address" })).toBeVisible();

    // When
    await pressInMenu();

    // Then
    await expectSignedOut(router);
  });

  it("asks about an unsent message alone beside an open form with nothing changed", async () => {
    // Given
    const router = await openWithUnsent({ session: adminSession });
    await userEvent.click(button("Minimise"));
    await router.navigate({ to: "/settings/system-email" });
    await userEvent.click(button("Edit settings"));
    await expect.element(page.getByRole("textbox", { name: "From address" })).toBeVisible();

    // When
    await pressInMenu();

    // Then
    await expect
      .element(page.getByRole("alertdialog", { name: "Sign out and discard your message?" }))
      .toBeVisible();
  });

  it("says that changed system email settings will be lost", async () => {
    // Given
    await open("/settings/system-email", { session: adminSession });
    await openSystemEmailForm();

    // When
    await pressInMenu();

    // Then
    await expect
      .element(question())
      .toHaveAccessibleDescription(
        "Your changes to the system email settings aren't saved, and they will be lost.",
      );
  });

  it("asks once about two pieces, saying what becomes of each", async () => {
    // Given
    const router = await openWithUnsent();
    await userEvent.click(button("Minimise"));
    await router.navigate({ href: `${inbox}/${row.id}` });
    await typeReply();

    // When
    await pressInMenu();

    // Then
    const asked = page.getByRole("alertdialog", { name: "Sign out with unfinished work?" });
    await expect
      .element(asked)
      .toHaveAccessibleDescription(
        "The message you're writing hasn't been sent, and it will be lost. Your reply hasn't been sent, and it will be lost.",
      );
    await expect.element(asked.getByRole("button", { name: "Stay" })).toBeVisible();
  });

  it("sets Sign out apart over work it loses, not over work that can be made again", async () => {
    // Given a typed message, which would be lost, then in its place the backup
    // codes of a setup.
    const router = await openWithUnsent();
    const lost = await lookOfSignOut("Keep writing");
    await discardUnsent();
    await router.navigate({ to: "/settings/security/two-factor" });
    await showSetupCodes();

    // When
    const kept = await lookOfSignOut("Stay");

    // Then
    expect(kept).not.toEqual(lost);
  });

  it("sets Sign out apart over changed system email settings, as over a message", async () => {
    // Given
    const router = await openWithUnsent({ session: adminSession });
    const lost = await lookOfSignOut("Keep writing");
    await discardUnsent();
    await router.navigate({ to: "/settings/system-email" });
    await openSystemEmailForm();

    // When
    const settings = await lookOfSignOut("Keep editing");

    // Then
    expect(settings).toEqual(lost);
  });

  it("sets Sign out apart over two pieces of which one is lost", async () => {
    // Given a typed message, then the backup codes of a setup beside it.
    const router = await openWithUnsent();
    const lost = await lookOfSignOut("Keep writing");
    await userEvent.click(button("Minimise"));
    await router.navigate({ to: "/settings/security/two-factor" });
    await showSetupCodes();

    // When
    const both = await lookOfSignOut("Stay");

    // Then
    expect(both).toEqual(lost);
  });

  it("does not set Sign out apart over two pieces of which none is lost", async () => {
    // Given a message being saved.
    const router = await open("/compose");
    await sendMessage();
    const one = await lookOfSignOut("Stay");

    // When the backup codes of a setup join it.
    await userEvent.click(button("Minimise"));
    await router.navigate({ to: "/settings/security/two-factor" });
    await showSetupCodes();
    const both = await lookOfSignOut("Stay");

    // Then
    expect(both).toEqual(one);
  });

  it("waits in the question, which can't call it back", async () => {
    // Given
    await openWithUnsent();
    await pressInMenu();
    const answered = holdSignOut(refused);

    // When
    await confirm();

    // Then
    await expect.element(question().getByRole("button", { name: "Signing out..." })).toBeVisible();
    await expect.element(question().getByRole("button", { name: "Keep writing" })).toBeDisabled();
    answered.resolve();
  });

  it("asks from Security too, and says there why it failed", async () => {
    // Given
    const router = await openWithUnsent();
    await router.navigate({ href: security });
    api.server.once("DELETE", current, refused);
    await userEvent.click(ownSignOut());

    // When
    await confirm();

    // Then
    await expect.element(question()).not.toBeInTheDocument();
    await expect
      .element(page.getByRole("main").getByRole("alert"))
      .toHaveTextContent("You're still signed in. Not now.");
    await expect.element(subject()).toHaveValue("Lunch");
  });

  it("asks at the toast's Try again too, on a phone whose sidebar is closed", async () => {
    // Given a Sign out that failed with nothing unsent, and a message typed
    // since.
    await open(inbox, { size: phoneSize });
    await userEvent.click(button("Open sidebar"));
    api.server.once("DELETE", current, refused);
    await pressInMenu();
    await expect.element(stillSignedIn()).toBeVisible();
    await userEvent.click(button("Compose"));
    await userEvent.type(subject(), "Lunch");
    await expect.element(menu()).not.toBeInTheDocument();

    // When
    await userEvent.click(button("Try again"));

    // Then
    await expect.element(question().getByRole("button", { name: "Keep writing" })).toBeVisible();
  });
});

/**
 * askInToast opens the question of the toast of a failed Sign out, over
 * changed system email settings.
 */
async function askInToast(): Promise<void> {
  await open("/settings/system-email", { session: adminSession });
  await expect.element(button("Edit settings")).toBeVisible();
  api.server.once("DELETE", current, refused);
  await pressInMenu();
  await expect.element(stillSignedIn()).toBeVisible();
  await openSystemEmailForm();
  await userEvent.click(button("Try again"));
  await expect.element(question()).toBeVisible();
}

describe("the question of a failed Sign out's toast", () => {
  it.each([
    { when: "is open", action: "Sign out", start: askInToast },
    {
      when: "waits for its Sign out",
      action: "Signing out...",
      start: async () => {
        await askInToast();
        const answered = holdSignOut(refused);
        onTestFinished(answered.resolve);
        await confirm();
      },
    },
  ])("is all there is to press, by pointer or key, while it $when", async ({ action, start }) => {
    // Given
    await start();
    await expect.element(question().getByRole("button", { name: action })).toBeVisible();

    // When: F6, which goes round the parts of the page, toasts included.
    await userEvent.keyboard("{F6}");
    await twoFrames();

    // Then
    expect(stillSignedIn().query()?.checkVisibility() ?? false).toBe(false);
    expect(button("Close").query()).toBeNull();
    expect(page.getByRole("region", { name: /notification/ }).query()).toBeNull();
    await expect.element(question()).toContainFocus();
  });

  it("takes its own toast off the page also beside another one", async () => {
    // Given
    await askInToast();

    // When
    showError("Couldn't archive");

    // Then
    await expect.element(page.getByText("Couldn't archive")).toBeVisible();
    expect(stillSignedIn().query()?.checkVisibility() ?? false).toBe(false);
  });

  it("keeps its words while it closes", async () => {
    // Given
    await askInToast();
    let closing = 0;
    const watch = new MutationObserver(() => {
      if (question().query()?.closest("[data-exiting]")) closing += 1;
    });
    watch.observe(document.body, { attributes: true, childList: true, subtree: true });
    onTestFinished(() => watch.disconnect());

    // When
    await userEvent.click(question().getByRole("button", { name: "Keep editing" }));

    // Then
    await expect.element(question()).not.toBeInTheDocument();
    expect(closing).toBeGreaterThan(0);
  });

  it("has its buttons in reach in a low window", async () => {
    // Given
    await askInToast();

    // When
    await page.viewport(narrowestWidth, 360);

    // Then
    const stay = question().getByRole("button", { name: "Keep editing" });
    await expect.element(stay).toBeInTheDocument();
    await twoFrames();
    await expect.element(stay).not.toBeCovered();
    await expect.element(question().getByRole("button", { name: "Sign out" })).not.toBeCovered();
  });

  it("gives the toast back to a member who stays, at its Try again", async () => {
    // Given
    await askInToast();

    // When
    await userEvent.click(question().getByRole("button", { name: "Keep editing" }));

    // Then
    await expect.element(stillSignedIn()).toBeVisible();
    await expect.element(button("Try again")).toHaveFocus();
  });

  it("gives the toast back with the new reason when that Sign out fails too", async () => {
    // Given
    await askInToast();
    api.server.once("DELETE", current, () =>
      problem(forbidden, "about:blank", { detail: "Not yet." }),
    );

    // When
    await confirm();

    // Then
    await expect.element(page.getByText("Not yet.")).toBeVisible();
    await expect.element(question()).not.toBeInTheDocument();
    await expect.element(button("Try again")).toHaveFocus();
    expect(stillSignedIn().elements()).toHaveLength(1);
  });
});

describe("a Sign out that fails once its page has gone", () => {
  it("says so in a toast on the page the member went to", async () => {
    // Given
    const router = await open(security);
    const answered = holdSignOut(refused);
    await userEvent.click(ownSignOut());
    await router.navigate({ href: inbox });
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();

    // When
    answered.resolve();

    // Then
    await expect.element(stillSignedIn()).toBeVisible();
    await expect.element(button("Try again")).toBeVisible();
  });

  it("says so in a toast too while the page the member went to still loads", async () => {
    // Given Security, left for a page whose loader waits.
    const router = await open(security);
    await expect.element(ownSignOut()).toBeEnabled();
    const answered = holdSignOut(refused);
    await userEvent.click(ownSignOut());
    await router.options.context.queryClient.invalidateQueries({ refetchType: "none" });
    const loaded = holdReads(api.server, "/api/v0/connected-accounts");
    const arrived = router.navigate({ to: "/settings/connected-accounts" });
    await expect.poll(() => router.state.status).toBe("pending");

    // When it fails, and then the page opens.
    answered.resolve();
    await expect.element(button("Try again")).toBeVisible();
    loaded.resolve();
    await arrived;

    // Then the toast has come along.
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();
    expect(stillSignedIn().elements()).toHaveLength(1);
  });
});

describe("the toast of a failed Sign out", () => {
  it("has an icon beside its words, which screen readers skip", async () => {
    // Given
    await open(inbox);
    api.server.once("DELETE", current, refused);

    // When
    await pressInMenu();

    // Then: an icon that shows, which the spinner whose room Try again keeps
    // does not, and that is no button's, as Close's X is.
    const toast = page.getByRole("alertdialog", { name: "You're still signed in" });
    await expect.element(toast).toBeVisible();
    const icons = [...toast.element().querySelectorAll("svg")].filter(
      (icon) => !icon.closest("button") && getComputedStyle(icon).visibility === "visible",
    );
    expect(icons.map((icon) => icon.getAttribute("aria-hidden"))).toEqual(["true"]);
  });

  it("signs out at Try again", async () => {
    // Given
    const router = await open(inbox);
    api.server.once("DELETE", current, refused);
    await pressInMenu();

    // When
    await userEvent.click(button("Try again"));

    // Then
    await expectSignedOut(router);
  });

  it("says that it tries again while that Sign out waits", async () => {
    // Given
    await open(inbox);
    api.server.once("DELETE", current, refused);
    await pressInMenu();
    await expect.element(button("Try again")).toBeVisible();
    const answered = holdSignOut(refused);

    // When
    await userEvent.click(button("Try again"));

    // Then
    await expect.element(button("Trying again...")).toBeVisible();
    answered.resolve();
  });

  it("fades in again as Try again fails for the same reason", async () => {
    // Given
    await open(inbox);
    api.server.on("DELETE", current, refused);
    await pressInMenu();
    await expect.element(stillSignedIn()).toBeVisible();
    const fades = vi.spyOn(Element.prototype, "animate");

    // When
    await userEvent.click(button("Try again"));

    // Then
    await expect.poll(signOutsSent).toBe(2);
    await expect.poll(() => fades.mock.calls.length).toBe(1);
    expect(fades.mock.contexts[0]).toBe(
      page.getByRole("alertdialog", { name: "You're still signed in" }).element(),
    );
  });

  it("says a failure once, in the newest toast", async () => {
    // Given a toast of an earlier Sign out.
    await open(inbox);
    api.server.on("DELETE", current, refused);
    await pressInMenu();
    await expect.element(stillSignedIn()).toBeVisible();

    // When the next one fails too.
    api.server.on("DELETE", current, () =>
      problem(forbidden, "about:blank", { detail: "Not yet." }),
    );
    await pressInMenu();

    // Then
    await expect.element(page.getByText("Not yet.")).toBeVisible();
    expect(stillSignedIn().elements()).toHaveLength(1);
  });
});

/**
 * endSession ends the session, which the page finds out from its next read,
 * and keeps the unsent message it holds.
 */
async function endSession(router: Router): Promise<void> {
  api.signedOut = true;
  await refreshNewest(router.options.context.queryClient);
  await expect.element(banner()).toBeVisible();
}

describe("a Sign out over a page kept signed out", () => {
  it("opens sign-in when every answer is lost, since the page knows the session ended", async () => {
    // Given
    const router = await openWithUnsent();
    await endSession(router);
    atGateway("DELETE", current, lose);
    atGateway("GET", current, lose);

    // When
    await pressInMenu();
    await confirm();

    // Then
    await expectSignedOut(router);
  });

  it("takes an earlier failure's toast away, which its banner makes false", async () => {
    // Given
    const router = await openWithUnsent();
    api.server.once("DELETE", current, refused);
    await pressInMenu();
    await confirm();
    await expect.element(stillSignedIn()).toBeVisible();

    // When
    await endSession(router);

    // Then
    await expect.element(stillSignedIn()).not.toBeInTheDocument();
    await expect.element(subject()).toHaveValue("Lunch");
  });

  it("takes Security's earlier failure away for good, also once the member signed in again", async () => {
    // Given a failure on Security, then an ended session.
    const router = await openWithUnsent();
    await router.navigate({ href: security });
    api.server.once("DELETE", current, refused);
    await userEvent.click(ownSignOut());
    await confirm();
    await expect.element(stillSignedIn()).toBeVisible();
    api.signedOut = true;
    await router.options.context.queryClient.refetchQueries({ type: "active" });
    await expect.element(banner()).toBeVisible();
    expect(stillSignedIn().query()).toBeNull();

    // When the member signs in again in another tab.
    api.signedOut = false;
    const otherTab = new BroadcastChannel("amplop-account");
    // oxlint-disable-next-line unicorn/require-post-message-target-origin -- a BroadcastChannel takes no origin.
    otherTab.postMessage("changed");
    onTestFinished(() => otherTab.close());

    // Then
    await expect.element(banner()).not.toBeInTheDocument();
    await expect.element(ownSignOut()).toBeEnabled();
    expect(stillSignedIn().query()).toBeNull();
  });
});
