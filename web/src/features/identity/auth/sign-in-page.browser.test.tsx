import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { AccountProviders, SignInResult } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { data, fakeServer, held, lose, memberSession, problem, type Server } from "@/test/server";
import { fakeClock } from "@/test/clock";
import { twoFrames } from "@/test/wait";

const created = 201;
const unauthorized = 401;
const fault = 500;

/**
 * The answer to a right password that asks for a code next.
 */
const codeNext: SignInResult = { step: "totp" };

const current = "/api/v0/sessions/current";

/**
 * openSignIn renders the app at sign-in for a visitor of server, on their way
 * to Connected accounts, and returns its router.
 */
async function openSignIn(server: Server) {
  // What Connected accounts reads before it draws.
  const providers: AccountProviders = { offered: [] };
  server.on("GET", "/api/v0/connected-accounts/providers", () => data(providers));
  const router = await appRouter("/sign-in?redirect=%2Fsettings%2Fconnected-accounts", server);
  await render(<RouterProvider router={router} />);
  return router;
}

const connectedAccounts = () => page.getByRole("heading", { level: 1, name: "Connected accounts" });

/**
 * sendPassword fills in the password step and presses Sign in.
 */
async function sendPassword(): Promise<void> {
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
  await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
  await userEvent.click(page.getByRole("button", { name: "Sign in" }));
}

/**
 * sendStep goes through sign-in up to step, the password or the code after it,
 * and sends that, which answer answers.
 */
async function sendStep(
  server: Server,
  step: "password" | "code",
  answer: () => Response,
): Promise<void> {
  server.on("POST", "/api/v0/sessions", () =>
    step === "password" ? answer() : data(codeNext, created),
  );
  server.on("POST", "/api/v0/sessions/totp", answer);
  await sendPassword();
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
 * signsIn starts the member's session on server and says so.
 */
const signsIn = (server: Server) => () => {
  server.session = memberSession;
  const result: SignInResult = { step: "complete" };
  return data(result, created);
};

/**
 * signsInThenLost starts the member's session on server and loses the answer
 * that says so. The fake server answers a look at the session from a route
 * only while it has one.
 */
const signsInThenLost = (server: Server) => () => {
  server.session = memberSession;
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

  it.each([
    {
      after: "a sign-up",
      state: { registeredEmail: "ana@example.com" },
      done: "Your account is created.",
    },
    {
      after: "a password change",
      state: { passwordResetEmail: "ana@example.com" },
      done: "Your password is changed.",
    },
  ])("names the account in its notice after $after", async ({ state, done }) => {
    // Given
    const router = await appRouter("/sign-in", fakeServer());

    // When
    await router.navigate({ to: "/sign-in", state });
    await render(<RouterProvider router={router} />);

    // Then
    const notice = page.getByText(`ana@example.com${done} Sign in with your new password.`);
    await expect.element(notice).toBeVisible();
    // The address on a line of its own, which getByText does not see.
    const element = notice.element();
    if (!(element instanceof HTMLElement)) throw new Error("The notice is no HTML element.");
    expect(element.innerText).toBe(`ana@example.com\n${done} Sign in with your new password.`);
  });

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
      // Forgot password's own guard finds nobody signed in.
      server.session = undefined;
      await router.navigate({ to: "/forgot-password" });

      // When the look, sent before, finds the session.
      answered.resolve();
      await twoFrames();

      // Then
      expect(router.latestLocation.pathname).toBe("/forgot-password");
    },
  );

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
