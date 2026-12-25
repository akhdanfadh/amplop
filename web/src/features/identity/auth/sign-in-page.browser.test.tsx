import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { AccountProviders, SignInResult } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { data, fakeServer, lose, memberSession } from "@/test/server";

const created = 201;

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

  it.each([
    ["password", "You are not signed in. Try signing in again."],
    ["code", "You are not signed in. Try the code again, or start sign-in again."],
  ])(
    "says a lost %s left the visitor signed out, once Check session finds no session",
    async (step, message) => {
      // Given a step whose request never reached the server.
      const server = fakeServer();
      server.on("POST", "/api/v0/sessions", () => {
        const result: SignInResult = { step: "totp" };
        return step === "password" ? lose() : data(result, created);
      });
      server.on("POST", "/api/v0/sessions/totp", () => lose());
      const router = await appRouter("/sign-in", server);
      await render(<RouterProvider router={router} />);
      await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
      await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
      await userEvent.click(page.getByRole("button", { name: "Sign in" }));
      if (step === "code") {
        await userEvent.click(page.getByRole("textbox", { name: "Authenticator code" }));
        await userEvent.keyboard("123456{Enter}");
      }

      // When the visitor checks the session.
      await userEvent.click(page.getByRole("button", { name: "Check session" }));

      // Then it says what to do, not that the check failed.
      await expect.element(page.getByText(message)).toBeVisible();
    },
  );
});
