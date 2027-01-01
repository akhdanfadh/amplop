import { describe, expect, it } from "vite-plus/test";
import { appRouter } from "@/test/app-router";
import { mailApi } from "@/test/mail-api";
import { data, fakeServer } from "@/test/server";
import type { FileRouteTypes } from "./routeTree.gen";

/**
 * The addresses the server writes into emails and redirects (the root
 * AGENTS.md, "API contract"): each stays a page however the app's pages
 * move, and TypeScript fails here when one is no longer a route.
 */
const entryPaths = [
  "/",
  "/sign-in",
  "/verify-email",
  "/reset-password",
  "/register/complete",
  "/security",
  "/connected-accounts",
] as const satisfies readonly FileRouteTypes["fullPaths"][];

/**
 * signedIn returns a member's server that answers the loaders of Connected
 * accounts (no account yet, Gmail offered) and of Security (two-factor
 * authentication off).
 */
function signedIn() {
  const { server } = mailApi([], []);
  server.on("GET", "/api/v0/totp", () =>
    data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false, offered: true }),
  );
  return server;
}

describe("entry addresses", () => {
  it.each(entryPaths)("%s opens a page, not Page not found", async (path) => {
    const router = await appRouter(path, path === "/sign-in" ? fakeServer() : signedIn());
    expect(router.state.matches.at(-1)?.routeId).not.toBe("__root__");
    expect(router.state.matches.every((match) => match.status === "success")).toBe(true);
  });

  it("opens the form from /sign-in?prompt=login, also for a signed-in member", async () => {
    // When
    const router = await appRouter("/sign-in?prompt=login", signedIn());

    // Then
    expect(router.state.location.href).toBe("/sign-in?prompt=login");
    expect(router.state.matches.every((match) => match.status === "success")).toBe(true);
  });

  it("opens Security from /security, in place of the entry address", async () => {
    const router = await appRouter("/security", signedIn());
    expect(router.state.location.pathname).toBe("/settings/security");
    expect(router.history.length).toBe(1);
  });

  it("opens Connected accounts from /connected-accounts with Google's outcome", async () => {
    const router = await appRouter("/connected-accounts?outcome=connected", signedIn());
    expect(router.state.location.pathname).toBe("/settings/connected-accounts");
    expect(router.state.location.search).toEqual({ outcome: "connected" });
    expect(router.history.length).toBe(1);
  });
});
