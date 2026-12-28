import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { TotpStatus } from "@/api/generated/model";
import { firstLoadHiddenMs } from "@/components/route-states";
import { refreshNewest } from "@/features/mail/conversations/mail-data";
import { appRouter } from "@/test/app-router";
import { boxOfWords } from "@/test/layout";
import { conversation, listedAccount, mailApi, message, type MailApi } from "@/test/mail-api";
import {
  atGateway,
  data,
  gatewayLogin,
  held,
  keepSilent,
  lose,
  memberSession,
  problem,
} from "@/test/server";
import { fullSize, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import { wordsShown } from "@/test/words-shown";

// The tests of what every Sign out of this browser does (useSignOut), through
// the app's own pages. What a session that ends by itself does is in
// session-end.browser.test.tsx.

const created = 201;
const noContent = 204;
const forbidden = 403;
const current = "/api/v0/sessions/current";

const twoFactorOff: TotpStatus = { status: "off", backupCodesLeft: 0, backupCodesWaiting: false };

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
  api.server.on("GET", "/api/v0/sessions", () => data({ sessions: [], maxSessions: 100 }));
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
    await expect.element(button("Sign out of this browser")).toBeEnabled();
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

describe("a Sign out", () => {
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
 * signOutsSent counts the Sign outs the server has got.
 */
const signOutsSent = () => api.server.requests.filter(({ method }) => method === "DELETE").length;

describe("the page after a Sign out that worked", () => {
  it.each([
    { from: "the member menu", start: () => open(inbox), signOut: pressInMenu },
    {
      from: "the question over an unsent message",
      start: () => openWithUnsent(),
      signOut: () => pressInMenu().then(confirm),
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
    vi.spyOn(router.routesById["/_auth/_signed-out"].options, "beforeLoad").mockImplementation(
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
    await userEvent.click(button("Sign out of this browser"));

    // When
    await userEvent.click(button("ana@example.com"));

    // Then
    await expect.element(menu().getByRole("button", { name: "Signing out..." })).toBeVisible();
    answered.resolve();
  });
});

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

describe("Sign out over unsent work", () => {
  it.each([
    {
      work: "a message in the compose window",
      address: "/compose",
      options: {},
      hold: () => userEvent.type(subject(), "Lunch"),
      title: "Sign out and discard your message?",
      stay: "Keep writing",
    },
    {
      work: "a message being saved",
      address: "/compose",
      options: {},
      hold: sendMessage,
      title: "Sign out while sending?",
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

describe("the toast of a failed Sign out", () => {
  it("has an icon beside its words, which screen readers skip", async () => {
    // Given
    await open(inbox);
    api.server.once("DELETE", current, refused);

    // When
    await pressInMenu();

    // Then: an icon that is no button's, as Close's X is.
    const toast = page.getByRole("alertdialog", { name: "You're still signed in" });
    await expect.element(toast).toBeVisible();
    const icons = [...toast.element().querySelectorAll("svg")].filter(
      (icon) => !icon.closest("button"),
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
});
