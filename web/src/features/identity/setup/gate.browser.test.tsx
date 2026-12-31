import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { QueryClientProvider } from "@tanstack/react-query";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { ApiError } from "@/api/transport";
import type { ListedSessions, TotpStatus } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import { rewindMoment } from "@/test/moment";
import { ownSignOut } from "@/test/own-sign-out";
import { testQueryClient } from "@/test/query-client";
import { data, fakeServer, held, lose, memberSession } from "@/test/server";
import { SetupGate } from "./gate";

const noContent = 204;
const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};
const noBrowsers: ListedSessions = { maxSessions: 100, lastActiveDelaySeconds: 3600, sessions: [] };

/**
 * app returns the gate around a home page, as the root route has it;
 * homeCheck is the home page's own beforeLoad.
 */
function app(homeCheck: () => void = () => {}) {
  const client = testQueryClient();
  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={client}>
        <SetupGate>
          <Outlet />
        </SetupGate>
      </QueryClientProvider>
    ),
  });
  const homeRoute = createRoute({
    getParentRoute: () => root,
    path: "/",
    beforeLoad: homeCheck,
    component: () => <h1>Home</h1>,
  });
  return createRouter({
    routeTree: root.addChildren([homeRoute]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
}

describe("SetupGate", () => {
  it("stays open through a sign-out, which asks nothing of setup again", async () => {
    // Given a signed-in page, and a setup check that never answers again.
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    server.on("GET", "/api/v0/sessions", () => data(noBrowsers));
    server.on("DELETE", "/api/v0/sessions/current", () => {
      server.session = undefined;
      return new Response(null, { status: noContent });
    });
    await render(<RouterProvider router={await appRouter("/settings/security", server)} />);
    const signOut = ownSignOut();
    await expect.element(signOut).toBeEnabled();
    server.on("GET", "/api/v0/setup", () => new Promise<Response>(() => {}));

    // When
    await userEvent.click(signOut);

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    // Once, as the page opened.
    expect(server.requests.filter((asked) => asked.path === "/api/v0/setup")).toHaveLength(1);
  });

  it("opens the mail, not the two-factor offer, for a member who opens setup later", async () => {
    // Given
    const { server } = mailApi([conversation(1)], [listedAccount(1, "ana@example.com")]);
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    const router = await appRouter("/setup", server);

    // When
    await render(<RouterProvider router={router} />);

    // Then
    await expect.element(page.getByText("Subject 1")).toBeVisible();
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  it("keeps the first load's loading view hidden at first, and leaves focus alone", async () => {
    // The setup check never answers.
    const server = fakeServer().install();
    server.on("GET", "/api/v0/setup", () => new Promise<Response>(() => {}));
    await render(<RouterProvider router={app()} />);
    const loading = page.getByRole("status");
    await expect.element(loading).toHaveTextContent("Loading...");
    const moment = rewindMoment(loading.element());
    await expect.element(loading).toHaveStyle("opacity: 0");
    moment.pass();
    await expect.element(loading).toHaveStyle("opacity: 1");
    expect(document.activeElement).not.toBe(loading.element());
  });

  it("swaps a failed check for the loading view on Try again, then opens the page", async () => {
    const server = fakeServer().install();
    const answer = held();
    // The second check waits, then answers that setup is done. Of two
    // routes alike the later answers first, so it is added first.
    server.once("GET", "/api/v0/setup", async (_asked, earlier) => {
      await answer.promise;
      return earlier();
    });
    // The first check never reaches the server.
    server.once("GET", "/api/v0/setup", () => lose());
    await render(<RouterProvider router={app()} />);

    const heading = page.getByRole("heading", { name: "Couldn't load this page" });
    await expect.element(heading).toHaveFocus();
    expect(document.title).toBe("Couldn't load this page - amplop");
    await userEvent.keyboard("{Tab}");
    await userEvent.keyboard("{Enter}");
    // At once, with focus, so the pressed button's going loses nothing.
    const loading = page.getByRole("status");
    await expect.element(loading).toHaveFocus();
    expect(loading.element().getAnimations()).toHaveLength(0);

    answer.resolve();
    await expect.element(page.getByRole("heading", { name: "Home" })).toBeVisible();
  });

  it("moves focus to the heading again when the check fails again", async () => {
    const server = fakeServer().install();
    server.on("GET", "/api/v0/setup", () => lose());
    await render(<RouterProvider router={app()} />);

    const heading = page.getByRole("heading", { name: "Couldn't load this page" });
    await expect.element(heading).toHaveFocus();
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.element(heading).toHaveFocus();
  });

  it("runs the page's own checks again on Try again", async () => {
    const server = fakeServer().install();
    // The first check never reaches the server; the next finds setup done.
    server.once("GET", "/api/v0/setup", () => lose());
    // The page's check fails behind the setup check's failure, once.
    let homeFails = true;
    await render(
      <RouterProvider
        router={app(() => {
          if (homeFails) {
            homeFails = false;
            throw new ApiError("network", { method: "GET" });
          }
        })}
      />,
    );

    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.element(page.getByRole("heading", { name: "Home" })).toBeVisible();
  });
});
