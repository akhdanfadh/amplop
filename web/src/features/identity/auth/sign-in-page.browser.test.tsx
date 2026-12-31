import { focusManager } from "@tanstack/react-query";
import { RouterProvider, type HistoryState } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type {
  AccountProviders,
  CurrentSession,
  SignInResult,
  TotpStatus,
} from "@/api/generated/model";
import { expectNothingOfAna, watchPage } from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import {
  copyThatUpdates,
  data,
  fakeServer,
  held,
  lose,
  memberSession,
  problem,
  updating,
  type Server,
} from "@/test/server";
import { fakeClock, seconds } from "@/test/clock";
import { twoFrames } from "@/test/wait";

const created = 201;
const unauthorized = 401;
const forbidden = 403;
const fault = 500;

/**
 * The answer to a right password that asks for a code next.
 */
const codeNext: SignInResult = { step: "totp" };

/**
 * notOffered has server offer no two-factor authentication after a password.
 */
function notOffered(server: Server): void {
  server.on("GET", "/api/v0/totp", () => data({ ...twoFactorOff, offered: false }));
}

const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};

const current = "/api/v0/sessions/current";

/**
 * openSignIn renders the app at sign-in for a visitor of server, on their way
 * to Connected accounts, and returns its router.
 */
async function openSignIn(server: Server) {
  // What Connected accounts reads before it draws.
  const providers: AccountProviders = { offered: [] };
  server.on("GET", "/api/v0/connected-accounts/providers", () => data(providers));
  notOffered(server);
  const router = await appRouter("/sign-in?redirect=%2Fsettings%2Fconnected-accounts", server);
  await render(<RouterProvider router={router} />);
  return router;
}

const connectedAccounts = () => page.getByRole("heading", { level: 1, name: "Connected accounts" });

/**
 * sendPassword fills in the password step, for the account of address, and
 * presses Sign in.
 */
async function sendPassword(address = "ana@example.com"): Promise<void> {
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), address);
  await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
  await userEvent.click(page.getByRole("button", { name: "Sign in" }));
}

/**
 * sendStep goes through sign-in up to step, the password or the code after it,
 * for the account of address, and sends that, which answer answers.
 */
async function sendStep(
  server: Server,
  step: "password" | "code",
  answer: () => Response | Promise<Response>,
  address?: string,
): Promise<void> {
  server.on("POST", "/api/v0/sessions", () =>
    step === "password" ? answer() : data(codeNext, created),
  );
  server.on("POST", "/api/v0/sessions/totp", answer);
  await sendPassword(address);
  if (step === "password") return;
  await userEvent.click(page.getByRole("textbox", { name: "Authenticator code" }));
  await userEvent.keyboard("123456{Enter}");
}

/**
 * holdLook keeps back the answer to the look at the session after a lost
 * sign-in. It returns asked, which the look's request resolves, and answered,
 * which the test resolves for it to get answer's answer.
 */
function holdLook(server: Server, answer: () => Response) {
  const asked = held();
  const answered = held();
  server.once("GET", current, async () => {
    asked.resolve();
    await answered.promise;
    return answer();
  });
  return { asked, answered };
}

/**
 * signsIn starts session, the member's when left out, on server and says so.
 */
const signsIn =
  (server: Server, session = memberSession) =>
  () => {
    server.session = session;
    const result: SignInResult = { step: "complete" };
    return data(result, created);
  };

/**
 * signsInThenLost starts session, the member's when left out, on server and
 * loses the answer that says so. The fake server answers a look at the session
 * from a route only while it has one.
 */
const signsInThenLost =
  (server: Server, session = memberSession) =>
  () => {
    server.session = session;
    return lose();
  };

/**
 * noSession is the server's answer while nobody is signed in.
 */
const noSession = () => problem(unauthorized, "/api/v0/problems/unauthenticated");

/**
 * watchAlerts returns the text of every alert the page draws from now on, also
 * of one gone again within a frame.
 */
function watchAlerts(): string[] {
  const seen: string[] = [];
  const watcher = new MutationObserver(() => {
    for (const alert of page.getByRole("alert").elements())
      if (alert.textContent) seen.push(alert.textContent);
  });
  watcher.observe(document.body, { subtree: true, childList: true, characterData: true });
  onTestFinished(() => watcher.disconnect());
  return seen;
}

/**
 * What the two pages that create no session hand sign-in, for Ana's account,
 * and what its notice then says was done.
 */
const handedOver = [
  {
    after: "a sign-up",
    state: { registeredEmail: "ana@example.com" },
    done: "Your account is created.",
  },
  {
    after: "a reset",
    state: { passwordResetEmail: "ana@example.com" },
    done: "Your password is changed.",
  },
];

// From where "Start sign-in again" leads back to the form, and the title there.

const waysBack = ["the code step", "the end of the attempt"] as const;
const wayBackTitle = {
  "the code step": "Verify your sign-in",
  "the end of the attempt": "This sign-in has ended",
};

/**
 * reachWayBack opens the form with state, what the page before handed on, sends
 * Ben's address in place of what it holds, and returns "Start sign-in again" at
 * from.
 */
async function reachWayBack(
  from: (typeof waysBack)[number],
  state: HistoryState | undefined,
): Promise<Locator> {
  const server = fakeServer();
  server.on("POST", "/api/v0/sessions", () => data(codeNext, created));
  server.on("POST", "/api/v0/sessions/totp", () =>
    problem(unauthorized, "/api/v0/problems/sign-in-challenge-invalid"),
  );
  const router = await appRouter("/sign-in", server);
  if (state) await router.navigate({ to: "/sign-in", state });
  await render(<RouterProvider router={router} />);
  await userEvent.clear(page.getByRole("textbox", { name: "Email address" }));
  await sendPassword("ben@example.com");
  await expect.element(page.getByRole("textbox", { name: "Authenticator code" })).toHaveFocus();
  if (from === "the end of the attempt") await userEvent.keyboard("123456{Enter}");
  await expect.element(title(wayBackTitle[from])).toBeVisible();
  return page.getByRole("button", { name: "Start sign-in again" });
}

const steps = [
  { step: "password", working: "Signing in..." },
  { step: "code", working: "Verifying..." },
] as const;

describe("sign-in", () => {
  it("returns the member to the page that sent them to sign in", async () => {
    const server = fakeServer();
    // A right password starts the session the next reads answer with.
    server.on("POST", "/api/v0/sessions", () => {
      server.session = memberSession;
      const result: SignInResult = { step: "complete" };
      return data(result, created);
    });
    const router = await openSignIn(server);

    await sendPassword();

    // The page drawn, its guard and loader passed, not only the address
    // the router is heading to.
    await expect.element(connectedAccounts()).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/connected-accounts");
  });

  it("opens that page straight after a code, since two-factor is on then", async () => {
    // Given a server that would still offer it.
    const server = fakeServer();
    const router = await openSignIn(server);
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));

    // When
    await sendStep(server, "code", signsIn(server));

    // Then
    await expect.element(connectedAccounts()).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/connected-accounts");
  });

  it.each(handedOver)(
    "says what $after did, and names its address only in the field",
    async ({ state, done }) => {
      // Given
      const router = await appRouter("/sign-in", fakeServer());

      // When
      await router.navigate({ to: "/sign-in", state });
      await render(<RouterProvider router={router} />);

      // Then
      const notice = `${done} Sign in with your new password.`;
      await expect.element(page.getByText(notice, { exact: true })).toBeVisible();
      await expect.element(title("Sign in to amplop")).toHaveAccessibleDescription(notice);
      await expect
        .element(page.getByRole("textbox", { name: "Email address" }))
        .toHaveValue("ana@example.com");
      expect(page.getByRole("main").element().textContent).not.toContain("ana@example.com");
    },
  );

  it.each(steps)(
    "enters by itself after a lost $step that signed the member in, and shows no failure meanwhile",
    async ({ step, working }) => {
      // Given a step that worked, its answer lost, and the look at the session
      // on its way.
      const server = fakeServer();
      const router = await openSignIn(server);
      const { asked, answered } = holdLook(server, () => data(memberSession));
      await sendStep(server, step, signsInThenLost(server));
      await asked.promise;
      await expect.element(page.getByRole("button", { name: working })).toBeVisible();
      expect(page.getByRole("alert").query()).toBeNull();
      const alerts = watchAlerts();

      // When
      answered.resolve();

      // Then
      await expect.element(connectedAccounts()).toBeVisible();
      expect(router.state.location.pathname).toBe("/settings/connected-accounts");
      expect(alerts).toEqual([]);
    },
  );

  it.each(
    steps.flatMap(({ step, working }) => [
      { step, working, answer: "that worked", answered: signsIn },
      { step, working, answer: "whose answer was lost", answered: signsInThenLost },
    ]),
  )(
    "says $working until the page after a $step $answer has loaded",
    async ({ step, working, answered }) => {
      // Given a page that waits for a read. The clock stands still, so no
      // loading view replaces the form.
      fakeClock();
      const server = fakeServer();
      const router = await openSignIn(server);
      const loaded = held();
      const providers: AccountProviders = { offered: [] };
      server.on("GET", "/api/v0/connected-accounts/providers", async () => {
        await loaded.promise;
        return data(providers);
      });

      // When
      await sendStep(server, step, answered(server));

      // Then
      await expect.poll(() => router.latestLocation.pathname).toBe("/settings/connected-accounts");
      await twoFrames();
      await expect.element(page.getByRole("button", { name: working })).toBeVisible();
      expect(page.getByRole("alert").query()).toBeNull();
      loaded.resolve();
      await expect.element(connectedAccounts()).toBeVisible();
    },
  );

  it.each(
    steps.flatMap(({ step }) => [
      { step, answer: "that worked", answered: signsIn },
      { step, answer: "whose answer was lost", answered: signsInThenLost },
    ]),
  )(
    "starts over, empty, after a $step $answer when the session is gone again",
    async ({ step, answered }) => {
      // Given a session that ends once the page has heard of it: from the
      // answer itself, or from the look at the session after a lost one.
      const server = fakeServer();
      const router = await openSignIn(server);
      server.on("GET", current, () => {
        server.session = undefined;
        return answered === signsIn ? noSession() : data(memberSession);
      });

      // When
      await sendStep(server, step, answered(server));

      // Then
      await expect
        .element(page.getByRole("button", { name: /^(Sign in|Verify and sign in)$/ }))
        .toBeVisible();
      expect(router.state.location.pathname).toBe("/sign-in");
      expect(page.getByRole("alert").query()).toBeNull();
      const field =
        step === "code"
          ? page.getByRole("textbox", { name: "Authenticator code" })
          : page.getByLabelText("Password", { exact: true });
      await expect.element(field).toHaveValue("");
    },
  );

  it.each(
    steps.flatMap(({ step }) => [
      { step, found: "finds no session", look: noSession },
      { step, found: "is lost too", look: lose },
      {
        step,
        found: "fails",
        look: () => problem(fault, "/api/v0/problems/internal-error"),
      },
    ]),
  )(
    "says to try again after a lost $step when the look at the session $found",
    async ({ step, look }) => {
      // Given
      const server = fakeServer();
      const router = await openSignIn(server);
      const { answered } = holdLook(server, look);
      answered.resolve();

      // When
      await sendStep(server, step, signsInThenLost(server));

      // Then
      await expect
        .element(page.getByRole("alert"))
        .toHaveTextContent("Can't reach amplop. Signing in might not have worked. Try again.");
      expect(router.state.location.pathname).toBe("/sign-in");
    },
  );

  it("says that the password is wrong, also once another tab has signed in", async () => {
    // Given another tab of this browser that signs in after this page opened.
    const server = fakeServer();
    const router = await openSignIn(server);

    // When
    await sendStep(server, "password", () => {
      server.session = memberSession;
      return problem(unauthorized, "/api/v0/problems/invalid-credentials", {
        detail: "Wrong password.",
      });
    });

    // Then
    await expect.element(page.getByRole("alert")).toHaveTextContent("Wrong password.");
    expect(router.state.location.pathname).toBe("/sign-in");
  });

  it.each(steps)(
    "leaves a member who went elsewhere during the look after a lost $step where they are",
    async ({ step }) => {
      // Given
      const server = fakeServer();
      const router = await openSignIn(server);
      const { asked, answered } = holdLook(server, () => data(memberSession));
      await sendStep(server, step, signsInThenLost(server));
      await asked.promise;
      await router.navigate({ to: "/forgot-password" });

      // When the look, sent before, finds the session.
      answered.resolve();
      await twoFrames();

      // Then
      expect(router.latestLocation.pathname).toBe("/forgot-password");
    },
  );

  // DESIGN.md, "Outcome screens": showing the form again keeps what was typed and
  // puts focus in the field.
  it.each(
    waysBack.flatMap((from) => [
      { from, opened: "an empty form", state: undefined },
      ...handedOver.map(({ after, state }) => ({ from, opened: `the form after ${after}`, state })),
    ]),
  )(
    "starts again from $from with the address typed in $opened, ready for the password",
    async ({ from, state }) => {
      // Given
      const again = await reachWayBack(from, state);

      // When
      await userEvent.click(again);

      // Then
      const password = page.getByLabelText("Password", { exact: true });
      await expect.element(password).toHaveFocus();
      await expect.element(password).toHaveValue("");
      await expect
        .element(page.getByRole("textbox", { name: "Email address" }))
        .toHaveValue("ben@example.com");
    },
  );

  // Another address may be typed by then.
  it.each(
    waysBack.flatMap((from) => handedOver.map(({ after, state }) => ({ from, after, state }))),
  )("says no more what $after did on starting again from $from", async ({ from, state }) => {
    // Given
    const again = await reachWayBack(from, state);

    // When
    await userEvent.click(again);

    // Then
    await expect.element(title("Sign in to amplop")).toBeVisible();
    expect(page.getByText(/Sign in with your new password/).query()).toBeNull();
  });

  it("takes no other way on in the code step during the look at the session", async () => {
    // Given
    const server = fakeServer();
    await openSignIn(server);
    const { asked, answered } = holdLook(server, noSession);

    // When
    await sendStep(server, "code", signsInThenLost(server));
    await asked.promise;

    // Then neither way on is there until the look has its answer: one would
    // drop the failure it may still say.
    const others = [
      page.getByRole("button", { name: "Use a backup code" }),
      page.getByRole("button", { name: "Start sign-in again" }),
    ];
    for (const other of others) expect(other.element()).toBeDisabled();
    answered.resolve();
    for (const other of others)
      // oxlint-disable-next-line no-await-in-loop -- one button at a time.
      await expect.element(other).toBeEnabled();
  });
});

const ana = memberSession;
const ben: CurrentSession = { ...memberSession, email: "ben@example.com" };

/**
 * openPressed opens the form as a pressed way to sign in does, in a browser
 * signed in as the member of session, or as nobody. It returns the server,
 * which has a mail, and the router.
 */
async function openPressed(session: CurrentSession | undefined) {
  const { server } = mailApi([conversation(1)], [listedAccount(1, "work@example.com")]);
  server.session = session;
  notOffered(server);
  const router = await appRouter("/sign-in?prompt=login", server);
  await render(<RouterProvider router={router} />);
  await expect.element(title("Sign in to amplop")).toBeVisible();
  return { router, server };
}

const title = (name: string) => page.getByRole("heading", { level: 1, name });

/**
 * expectMailOf waits for the Inbox of the member who signs in with email.
 */
async function expectMailOf(email: string): Promise<void> {
  await expect.element(page.getByText("Subject 1")).toBeVisible();
  await expect.element(page.getByRole("button", { name: email })).toBeVisible();
}

/**
 * coverPage has another tab say that the session changed, and returns once the
 * page is covered while the server is asked who is signed in, which it never
 * answers.
 */
async function coverPage(server: Server): Promise<void> {
  const asked = held();
  server.once("GET", current, () => {
    asked.resolve();
    return new Promise<Response>(() => {});
  });
  const otherTab = new BroadcastChannel("amplop-account");
  onTestFinished(() => otherTab.close());
  // oxlint-disable-next-line unicorn/require-post-message-target-origin -- a BroadcastChannel takes no origin.
  otherTab.postMessage("changed");
  await asked.promise;
  await expect.element(page.getByText("Subject 1")).not.toBeVisible();
}

describe("sign-in where someone is signed in already", () => {
  it.each(steps)(
    "opens the mail of the member a $step signed in, not of the one before",
    async ({ step }) => {
      // Given
      const { server } = await openPressed(ana);
      expectNothingOfAna();

      // When
      await sendStep(server, step, signsIn(server, ben), ben.email);

      // Then
      await expectMailOf(ben.email);
    },
  );

  it.each(steps)(
    "opens the mail of the member a lost $step signed in, not of the one before",
    async ({ step }) => {
      // Given
      const { server } = await openPressed(ana);

      // When
      await sendStep(server, step, signsInThenLost(server, ben), ben.email);

      // Then
      await expectMailOf(ben.email);
    },
  );

  it.each(
    steps.flatMap(({ step }) => [
      { step, answer: "answered", signs: signsIn },
      { step, answer: "lost", signs: signsInThenLost },
    ]),
  )(
    "shows nothing of the member whose mail this tab had open, after a $step for another account was $answer",
    async ({ step, signs }) => {
      // Given Ana's mail, read in this tab, from where a password reset's page
      // led to sign-in.
      const api = mailApi([conversation(1)], [listedAccount(1, "work@example.com")]);
      notOffered(api.server);
      const router = await appRouter("/", api.server);
      await render(<RouterProvider router={router} />);
      await expectMailOf(ana.email);
      await router.navigate({ to: "/forgot-password" });
      await userEvent.click(page.getByRole("link", { name: /sign in/i }));
      await expect.element(title("Sign in to amplop")).toBeVisible();
      api.conversations = [conversation(2)];
      const ofAna: string[] = [];
      watchPage(() => {
        const text = document.body.textContent;
        if (/Subject 1|ana@example\.com/.test(text)) ofAna.push(text);
      });

      // When
      await sendStep(api.server, step, signs(api.server, ben), ben.email);

      // Then
      await expect.element(page.getByText("Subject 2")).toBeVisible();
      await expect.element(page.getByRole("button", { name: ben.email })).toBeVisible();
      await twoFrames();
      expect(ofAna).toEqual([]);
    },
  );

  it.each(
    steps.flatMap(({ step }) => [
      { step, shown: "on screen", covered: false },
      { step, shown: "covered since another tab's news", covered: true },
    ]),
  )(
    "takes the mail the logo opened away, $shown, and opens the start page once, when the $step is answered after that",
    async ({ step, covered }) => {
      // Given Ben's sign-in with no answer yet, and Ana's mail.
      const { router, server } = await openPressed(ana);
      const asked = held();
      const answered = held();
      const answer = async () => {
        asked.resolve();
        await answered.promise;
        return signsIn(server, ben)();
      };
      await sendStep(server, step, answer, ben.email);
      await asked.promise;
      await userEvent.click(page.getByRole("link", { name: "amplop" }));
      await expectMailOf(ana.email);
      // What was on screen each time the start page was asked for.
      const startPageOpens: string[] = [];
      router.options.context.openStartPage = () =>
        startPageOpens.push(document.body.innerText.trim());
      if (covered) await coverPage(server);

      // When
      answered.resolve();

      // Then
      await expect.poll(() => startPageOpens).toEqual([""]);
      await twoFrames();
      expect(startPageOpens).toEqual([""]);
      expect(document.body.innerText.trim()).toBe("");
    },
  );

  it.each(
    steps.flatMap(({ step }) => [
      { step, since: "before the form opened", before: ana },
      { step, since: "in another tab meanwhile", before: undefined },
    ]),
  )(
    "keeps the mail of a member signed in $since shut after another's lost $step, also at the second try",
    async ({ step, before }) => {
      // Given a sign-in of Ben's that never arrives.
      const { router, server } = await openPressed(before);
      const lost = () => {
        server.session = ana;
        return lose();
      };
      const looks = () => server.requests.filter((asked) => asked.path === current).length;
      const failure = page.getByRole("alert").getByText(/Signing in might not have worked/);
      await sendStep(server, step, lost, ben.email);
      await expect.element(failure).toBeVisible();
      expect(looks()).toBe(1);

      // When
      const field =
        step === "code"
          ? page.getByRole("textbox", { name: "Authenticator code" })
          : page.getByLabelText("Password", { exact: true });
      await userEvent.click(field);
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.poll(looks).toBe(2);
      await expect
        .element(page.getByRole("button", { name: /^(Sign in|Verify and sign in)$/ }))
        .toBeVisible();
      await expect.element(failure).toBeVisible();
      expect(router.latestLocation.pathname).toBe("/sign-in");
      expectNothingOfAna();
    },
  );

  // Sign In's email in the API contract: "Letters A to Z match in either case."
  // It says nothing of the case of the session's address, so either may have
  // capitals.
  it.each([
    { signedIn: "ana@example.com", typed: "ana@example.com" },
    { signedIn: "ana@example.com", typed: "Ana@Example.com" },
    { signedIn: "Ana@Example.com", typed: "ana@example.com" },
  ])(
    "opens the member's own mail after a lost sign-in as $typed over the session of $signedIn",
    async ({ signedIn, typed }) => {
      // Given
      const { server } = await openPressed({ ...memberSession, email: signedIn });

      // When
      await sendStep(server, "password", () => lose(), typed);

      // Then
      await expectMailOf(signedIn);
    },
  );

  // The same sentence: no other letter does, so each pair is two accounts.
  it.each([
    { signedIn: "élise@example.com", typed: "Élise@example.com" },
    // The Kelvin sign, which toLowerCase turns into a k.
    { signedIn: "ken@example.com", typed: "\u212Aen@example.com" },
  ])(
    "keeps the mail of $signedIn shut after a lost sign-in as $typed",
    async ({ signedIn, typed }) => {
      // Given
      const { router, server } = await openPressed({ ...memberSession, email: signedIn });

      // When
      await sendStep(server, "password", () => lose(), typed);

      // Then
      await expect
        .element(page.getByRole("alert"))
        .toHaveTextContent("Can't reach amplop. Signing in might not have worked. Try again.");
      expect(router.latestLocation.pathname).toBe("/sign-in");
    },
  );
});

/**
 * openCodeStep opens the form in a browser signed in as Ana and sends Ben's
 * password, which asks for a code next. The step says nothing of Ana. It
 * returns the server and the router.
 */
async function openCodeStep() {
  const { router, server } = await openPressed(ana);
  server.on("POST", "/api/v0/sessions", () => data(codeNext, created));
  await sendPassword(ben.email);
  await expect.element(title("Verify your sign-in")).toBeVisible();
  expectNothingOfAna();
  return { router, server };
}

describe("a sign-in that meets amplop's update", () => {
  it.each(steps)(
    "says once the update shows that a lost $step might not have worked, and waits no longer",
    async ({ step, working }) => {
      // Given
      const clock = fakeClock();
      const server = fakeServer();
      await openSignIn(server);
      const copy = copyThatUpdates();

      // When the sign-in works, and the old copy stops before it says so.
      await sendStep(server, step, () => {
        copy.state = "updating";
        return signsInThenLost(server)();
      });
      await seconds(clock, 1);
      await expect.element(page.getByRole("button", { name: working })).toBeVisible();
      await seconds(clock, 3);

      // Then
      await expect
        .element(page.getByRole("alert"))
        .toMatchTextContent(/Signing in might not have worked\. Try again\./u);
      await expect.element(page.getByRole("button", { name: working })).not.toBeInTheDocument();
    },
  );

  it.each(steps)(
    "leaves the mail the logo opened when the $step is refused after that",
    async ({ step }) => {
      // Given Ben's sign-in with no answer yet, and Ana's mail.
      const clock = fakeClock();
      const { router, server } = await openPressed(ana);
      const copy = copyThatUpdates();
      const asked = held();
      const answered = held();
      await sendStep(
        server,
        step,
        async () => {
          asked.resolve();
          await answered.promise;
          return updating();
        },
        ben.email,
      );
      await asked.promise;
      await userEvent.click(page.getByRole("link", { name: "amplop" }));
      await expectMailOf(ana.email);
      let startPageOpens = 0;
      router.options.context.openStartPage = () => startPageOpens++;

      // When
      copy.state = "updating";
      answered.resolve();
      await seconds(clock, 4);

      // Then
      await expect.element(page.getByRole("region", { name: "Updating" })).toBeVisible();
      await expectMailOf(ana.email);
      expect(startPageOpens).toBe(0);
    },
  );
});

describe("the code step where someone is signed in already", () => {
  it("leaves them signed in: the logo opens their mail", async () => {
    // Given
    await openCodeStep();

    // When
    await userEvent.click(page.getByRole("link", { name: "amplop" }));

    // Then
    await expectMailOf(ana.email);
  });

  it("starts again at the form, and says nothing of them", async () => {
    // Given
    await openCodeStep();

    // When
    await userEvent.click(page.getByRole("button", { name: "Start sign-in again" }));

    // Then
    await expect.element(title("Sign in to amplop")).toBeVisible();
    expectNothingOfAna();
  });

  it("says nothing of them when the attempt has ended", async () => {
    // Given
    const { server } = await openCodeStep();
    server.on("POST", "/api/v0/sessions/totp", () =>
      problem(unauthorized, "/api/v0/problems/sign-in-challenge-invalid", {
        detail: "Enter your email and password to start sign-in again.",
      }),
    );

    // When
    await userEvent.click(page.getByRole("textbox", { name: "Authenticator code" }));
    await userEvent.keyboard("123456{Enter}");

    // Then
    await expect.element(title("This sign-in has ended")).toBeVisible();
    expectNothingOfAna();
  });

  // Nothing on the page shows what is still in memory.
  it("holds the typed password no more", async () => {
    // When
    const { router } = await openCodeStep();

    // Then
    const sent = router.options.context.queryClient.getMutationCache();
    await expect.poll(() => sent.getAll()).toHaveLength(0);
  });
});

const maintenanceNotice = () =>
  page.getByText("amplop is under maintenance. Only administrators can sign in for now.", {
    exact: true,
  });

/**
 * openDuring opens the form while amplop is under maintenance, and returns the
 * server, and end, which ends it.
 */
async function openDuring() {
  const server = fakeServer();
  let underMaintenance = true;
  server.on("GET", "/api/v0/maintenance", () => data({ underMaintenance }));
  await openSignIn(server);
  return {
    server,
    end: () => {
      underMaintenance = false;
    },
  };
}

describe("sign-in during maintenance", () => {
  it("says above the form, before anyone types, who can sign in", async () => {
    // When
    await openDuring();

    // Then
    await expect.element(maintenanceNotice()).toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toBeBelow(maintenanceNotice());
  });

  // The title takes focus, so what it doesn't read goes unheard.
  it.each([
    {
      what: "the notice",
      state: {},
      read: "amplop is under maintenance. Only administrators can sign in for now.",
    },
    {
      what: "the notice after that the session ended",
      state: { sessionEnded: true },
      read: "You've been signed out. Sign in to continue. amplop is under maintenance. Only administrators can sign in for now.",
    },
  ])("reads $what with the title", async ({ state, read }) => {
    // Given
    const server = fakeServer();
    server.on("GET", "/api/v0/maintenance", () => data({ underMaintenance: true }));
    const router = await appRouter("/sign-in", server);

    // When
    await router.navigate({ to: "/sign-in", state });
    await render(<RouterProvider router={router} />);

    // Then
    await expect.element(title("Sign in to amplop")).toHaveAccessibleDescription(read);
  });

  // A live region reads only what changes after it is there (WAI-ARIA 1.2,
  // "aria-live"), and a title that has focus is not read again.
  it("announces a notice that comes after the title took focus", async () => {
    // Given
    const server = fakeServer();
    const answer = held();
    server.on("GET", "/api/v0/maintenance", async () => {
      await answer.promise;
      return data({ underMaintenance: true });
    });
    await openSignIn(server);
    await expect.element(title("Sign in to amplop")).toHaveFocus();
    // Hidden to Vitest while empty, since it draws no box; Chromium lists it.
    const regions = page.getByRole("status", { includeHidden: true }).elements();

    // When
    answer.resolve();

    // Then
    await expect.element(maintenanceNotice()).toBeVisible();
    const notice = maintenanceNotice().element();
    expect(regions.filter((region) => region.contains(notice))).toHaveLength(1);
  });

  it("shows the form and no notice when it can't tell", async () => {
    // Given
    const server = fakeServer();
    const asked = held();
    server.on("GET", "/api/v0/maintenance", () => {
      asked.resolve();
      return problem(fault);
    });

    // When
    await openSignIn(server);
    await asked.promise;
    await twoFrames();

    // Then
    await expect.element(page.getByRole("button", { name: "Sign in" })).toBeVisible();
    expect(maintenanceNotice().query()).toBeNull();
  });

  it("says under the button why a member can't sign in", async () => {
    // Given
    const { server } = await openDuring();
    server.on("POST", "/api/v0/sessions", () =>
      problem(forbidden, "/api/v0/problems/under-maintenance", {
        detail: "You can't sign in during maintenance. Try again later.",
      }),
    );

    // When
    await sendPassword();

    // Then
    const refusal = page.getByRole("alert");
    await expect
      .element(refusal)
      .toHaveTextContent("You can't sign in during maintenance. Try again later.");
    await expect.element(refusal).toBeBelow(page.getByRole("button", { name: "Sign in" }));
  });

  it("says nothing of it to an administrator who is asked for a code", async () => {
    // Given
    const { server } = await openDuring();
    server.on("POST", "/api/v0/sessions", () => data(codeNext, created));

    // When
    await sendPassword();

    // Then
    await expect.element(title("Verify your sign-in")).toBeVisible();
    expect(maintenanceNotice().query()).toBeNull();
  });

  it("takes the notice away once someone comes back after maintenance ended", async () => {
    // Given
    const clock = fakeClock();
    onTestFinished(() => focusManager.setFocused(undefined));
    const { end } = await openDuring();
    await expect.element(maintenanceNotice()).toBeVisible();
    end();
    // Past the time an answer counts as fresh.
    await seconds(clock, 60);

    // When
    focusManager.setFocused(false);
    focusManager.setFocused(true);

    // Then
    await expect.element(maintenanceNotice()).not.toBeInTheDocument();
  });
});

const usualResetLead = "Enter the email address you sign in with.";
const addressField = () => page.getByRole("textbox", { name: "Email address" });

/**
 * sendExpired renders sign-in and sends an expired password. It returns the
 * router, and what the render returned.
 */
async function sendExpired() {
  const server = fakeServer();
  server.on("POST", "/api/v0/sessions", () =>
    problem(forbidden, "/api/v0/problems/password-expired", { title: "Password expired" }),
  );
  server.on("POST", "/api/v0/password-reset/links", () => data({ status: "requested" }));
  const router = await appRouter("/sign-in", server);
  const screen = await render(<RouterProvider router={router} />);
  await sendPassword();
  await expect.element(page.getByRole("heading", { name: "Reset your password" })).toBeVisible();
  return { router, screen };
}

describe("sign-in with a password that a restore expired", () => {
  const reason =
    "Your password no longer works, because amplop was restored from a backup. amplop can email you a link to choose a new one.";

  it("opens the page that sends a link, with the reason and the address filled in", async () => {
    // When
    const { router } = await sendExpired();

    // Then
    await expect.element(page.getByText(reason)).toBeVisible();
    await expect.element(addressField()).toHaveValue("ana@example.com");
    expect(router.state.location.pathname).toBe("/forgot-password");
    // The address is personal, and an address bar is kept in the history.
    expect(router.state.location.href).not.toContain("ana");
  });

  it("says the reason again after a reload", async () => {
    // Given
    const { router, screen } = await sendExpired();

    // When
    await screen.unmount();
    await render(<RouterProvider router={router} />);

    // Then
    await expect.element(page.getByText(reason)).toBeVisible();
    await expect.element(addressField()).toHaveValue("ana@example.com");
  });

  it("gives no reason once another address can be typed", async () => {
    // Given
    await sendExpired();
    await userEvent.click(page.getByRole("button", { name: "Send reset link" }));

    // When
    await userEvent.click(page.getByRole("button", { name: "Ask again or change the address" }));

    // Then
    await expect.element(page.getByText(usualResetLead)).toBeVisible();
    await expect.element(addressField()).toHaveValue("ana@example.com");
    expect(page.getByText(reason).query()).toBeNull();
  });
});

describe('"Forgot password?" at sign-in', () => {
  it.each([
    { typed: "ana@example.com", name: "the address typed at sign-in" },
    // What cannot be an address yet comes along too, to be mended there.
    { typed: "ana@", name: "an address typed by half" },
    { typed: "", name: "nothing where nothing was typed" },
  ])("opens the page that sends a link with $name", async ({ typed }) => {
    // Given
    const router = await appRouter("/sign-in");
    await render(<RouterProvider router={router} />);
    await userEvent.fill(addressField(), typed);

    // When
    await userEvent.click(page.getByRole("link", { name: "Forgot password?" }));

    // Then: nobody's password is known to have expired.
    await expect.element(page.getByText(usualResetLead)).toBeVisible();
    await expect.element(addressField()).toHaveValue(typed);
    expect(router.state.location.href).toBe("/forgot-password");
  });
});
