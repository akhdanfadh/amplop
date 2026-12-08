import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { AccountProviders, SignInResult } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { data, fakeServer, memberSession } from "@/test/server";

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
});
