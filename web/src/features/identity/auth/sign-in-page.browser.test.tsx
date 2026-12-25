import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { AccountProviders, SignInResult } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { data, fakeServer, held, lose, memberSession, problem, type Server } from "@/test/server";

const created = 201;
const fault = 500;

/**
 * The answer to a right password that asks for a code next.
 */
const codeNext: SignInResult = { step: "totp" };

/**
 * openSignIn renders the app at sign-in for a visitor of server.
 */
async function openSignIn(server: Server): Promise<void> {
  const router = await appRouter("/sign-in", server);
  await render(<RouterProvider router={router} />);
}

/**
 * sendPassword fills in the password step and presses Sign in.
 */
async function sendPassword(): Promise<void> {
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
  await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
  await userEvent.click(page.getByRole("button", { name: "Sign in" }));
}

/**
 * loseStep goes through sign-in up to step, the password or the code after
 * it, and loses that step's answer.
 */
async function loseStep(server: Server, step: "password" | "code"): Promise<void> {
  server.on("POST", "/api/v0/sessions", () =>
    step === "password" ? lose() : data(codeNext, created),
  );
  server.on("POST", "/api/v0/sessions/totp", () => lose());
  await sendPassword();
  if (step === "password") return;
  await userEvent.click(page.getByRole("textbox", { name: "Authenticator code" }));
  await userEvent.keyboard("123456{Enter}");
}

/**
 * pressCheck presses the button a lost step offers.
 */
async function pressCheck(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "Check if I'm signed in" }));
}

describe("sign-in", () => {
  it("returns the member to the page that sent them to sign in", async () => {
    const server = fakeServer();
    // A right password starts the session the next reads answer with.
    server.on("POST", "/api/v0/sessions", () => {
      server.session = memberSession;
      const result: SignInResult = { step: "complete" };
      return data(result, created);
    });
    // The page signed in to, Connected accounts, reads the providers
    // before it draws.
    const providers: AccountProviders = { offered: [] };
    server.on("GET", "/api/v0/connected-accounts/providers", () => data(providers));
    const router = await appRouter("/sign-in?redirect=%2Fsettings%2Fconnected-accounts", server);
    await render(<RouterProvider router={router} />);

    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
    await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
    await userEvent.click(page.getByRole("button", { name: "Sign in" }));

    // The page drawn, its guard and loader passed, not only the address
    // the router is heading to.
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();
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

  it.each(["password", "code"] as const)(
    "says after a lost %s that signing in might not have worked, and to check first",
    async (step) => {
      // Given
      const server = fakeServer();
      await openSignIn(server);

      // When
      await loseStep(server, step);

      // Then
      await expect
        .element(
          page.getByRole("alert").filter({
            hasText:
              "Signing in might not have worked. Check if you're signed in before trying again.",
          }),
        )
        .toBeVisible();
    },
  );

  it.each([
    ["password", "You're not signed in. Try signing in again."],
    ["code", "You're not signed in. Try the code again, or start sign-in again."],
  ] as const)(
    "says a lost %s left the visitor signed out, once Check if I'm signed in finds no session",
    async (step, message) => {
      // Given a step whose request never reached the server.
      const server = fakeServer();
      await openSignIn(server);
      await loseStep(server, step);

      // When the visitor asks whether they are signed in.
      await pressCheck();

      // Then it says what to do, not that the check failed.
      await expect.element(page.getByText(message)).toBeVisible();
    },
  );

  it.each(["password", "code"] as const)(
    "says why Check if I'm signed in failed after a lost %s",
    async (step) => {
      // Given a step whose answer was lost, and a server that then fails to
      // read the session.
      const server = fakeServer();
      await openSignIn(server);
      await loseStep(server, step);
      server.session = memberSession;
      server.on("GET", "/api/v0/sessions/current", () =>
        problem(fault, "/api/v0/problems/internal-error", { detail: "The check failed." }),
      );

      // When
      await pressCheck();

      // Then
      await expect.element(page.getByText("The check failed.")).toBeVisible();
    },
  );

  it.each(["password", "code"] as const)(
    "asks to check again after a lost %s when an earlier sign-in's answer ends the check",
    async (step) => {
      // Given a sign-in still unanswered when its form was left, a later one
      // that lost its step, and the check of that one on its way.
      const server = fakeServer();
      await openSignIn(server);
      const earlier = held();
      server.once("POST", "/api/v0/sessions", async () => {
        await earlier.promise;
        return data(codeNext, created);
      });
      await sendPassword();
      await userEvent.click(page.getByRole("link", { name: "Forgot password?" }));
      await userEvent.click(page.getByRole("link", { name: "Back to sign in" }));
      await loseStep(server, step);
      server.session = memberSession;
      server.on("GET", "/api/v0/sessions/current", async () => {
        await held().promise;
        return data(memberSession);
      });
      await pressCheck();
      await expect.element(page.getByRole("button", { name: "Checking..." })).toBeVisible();

      // When the earlier sign-in's answer clears what the app read, the
      // check with it.
      earlier.resolve();

      // Then
      await expect.element(page.getByText("Couldn't check. Try again.")).toBeVisible();
    },
  );
});
