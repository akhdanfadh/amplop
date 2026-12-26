import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import {
  HeadContent,
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { z } from "zod";
import { ApiError } from "@/api/transport";
import { fakeClock } from "@/test/clock";
import { focusRingCut } from "@/test/focus-ring";
import { NotFound, RouteError, RoutePending, StateRegion, firstLoadHiddenMs } from "./route-states";

/**
 * app returns a router with one page at /, whose checks run beforeLoad and
 * whose content is Page, opened at address.
 */
function app(beforeLoad: () => void, Page: () => React.ReactNode, address = "/") {
  const root = createRootRoute();
  const home = createRoute({ getParentRoute: () => root, path: "/", beforeLoad, component: Page });
  return createRouter({
    routeTree: root.addChildren([home]),
    history: createMemoryHistory({ initialEntries: [address] }),
    defaultErrorComponent: RouteError,
    defaultNotFoundComponent: NotFound,
  });
}

/**
 * How long a router holds a pending view once shown, as the app's does
 * after its first load (the router's pendingAtLeastMs).
 */
const pendingAtLeastMs = 500;

function Inbox() {
  return <h1>Inbox</h1>;
}

/**
 * Pane is a page that holds the main, with a state in a pane beside it.
 */
function Pane() {
  return (
    <>
      <main aria-label="Inbox">
        <h1>Inbox</h1>
      </main>
      <StateRegion value="pane">
        <NotFound />
      </StateRegion>
    </>
  );
}

/**
 * Broken is a page whose own code fails.
 */
function Broken(): React.ReactNode {
  throw new Error("bug");
}

beforeEach(() => {
  // React reports every error a boundary catches; these tests cause them.
  vi.spyOn(console, "error").mockImplementation(() => {});
});

describe("RouteError", () => {
  it("says what failed, keeps the reference, and runs the page's checks again", async () => {
    const busy = new ApiError("http", {
      method: "GET",
      status: 503,
      problem: { title: "Service busy" },
      requestId: "req-1",
    });
    const check = vi.fn<() => void>().mockImplementationOnce(() => {
      throw busy;
    });
    await render(<RouterProvider router={app(check, Inbox)} />);

    const heading = page.getByRole("heading", { name: "Couldn't load this page" });
    await expect.element(heading).toHaveFocus();
    await expect.element(page.getByText("Service busy. Nothing you saved is lost.")).toBeVisible();
    await expect.element(page.getByText("req-1")).toBeVisible();
    expect(document.title).toBe("Couldn't load this page - amplop");
    // The focused heading announces it; an alert would say it twice.
    expect(page.getByRole("alert").query()).toBeNull();

    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.element(page.getByRole("heading", { name: "Inbox" })).toBeVisible();
    expect(check).toHaveBeenCalledTimes(2);
    // The error's title goes with it.
    expect(document.title).not.toContain("Couldn't load");
  });

  it("gives focus, its ring whole, to the loading view while Try again runs the checks", async () => {
    const clock = fakeClock();
    const busy = new ApiError("http", { method: "GET", status: 503, requestId: "req-2" });
    let calls = 0;
    // The second check runs until the test lets it finish, however long the
    // checks below take on a busy machine.
    let finish: (() => void) | undefined;
    const check = async () => {
      calls += 1;
      if (calls === 1) throw busy;
      await new Promise<void>((resolve) => {
        finish = resolve;
      });
    };
    const root = createRootRoute();
    const home = createRoute({
      getParentRoute: () => root,
      path: "/",
      beforeLoad: check,
      component: Inbox,
    });
    const router = createRouter({
      routeTree: root.addChildren([home]),
      history: createMemoryHistory({ initialEntries: ["/"] }),
      defaultErrorComponent: RouteError,
      defaultPendingComponent: RoutePending,
      defaultPendingMs: 0,
      defaultPendingMinMs: pendingAtLeastMs,
    });
    await render(<RouterProvider router={router} />);
    // The router holds the pending view it showed at once, then shows the
    // failure.
    await expect.element(page.getByRole("status")).toBeInTheDocument();
    await clock.advance(pendingAtLeastMs);

    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();
    retry.element().focus();
    await userEvent.keyboard("{Enter}");
    // The error view is hidden, not gone, while the checks run.
    await expect.element(page.getByRole("status")).toHaveFocus();
    expect(focusRingCut(page.getByRole("status").element())).toBeUndefined();
    finish?.();
    await clock.advance(pendingAtLeastMs);
    await expect.element(page.getByRole("heading", { name: "Inbox" })).toBeVisible();
  });

  it("offers Reload, and the start page, when the page's own code fails", async () => {
    await render(<RouterProvider router={app(() => {}, Broken)} />);

    await expect
      .element(page.getByRole("heading", { name: "This page stopped working" }))
      .toHaveFocus();
    await expect.element(page.getByRole("button", { name: "Reload" })).toBeVisible();
    // A way out when the same page fails on every load.
    await expect
      .element(page.getByRole("link", { name: "open amplop's start page" }))
      .toHaveAttribute("href", "/");
  });

  it("shows Page not found for an address whose search its route refuses", async () => {
    // e.g. an old link's ?account=abc, which Reload would only repeat.
    const root = createRootRoute();
    const inbox = createRoute({
      getParentRoute: () => root,
      path: "/",
      validateSearch: z.object({ account: z.number().optional() }),
      component: Inbox,
    });
    const router = createRouter({
      routeTree: root.addChildren([inbox]),
      history: createMemoryHistory({ initialEntries: ["/?account=abc"] }),
      defaultErrorComponent: RouteError,
      defaultNotFoundComponent: NotFound,
    });
    await render(<RouterProvider router={router} />);
    await expect.element(page.getByRole("heading", { name: "Page not found" })).toBeVisible();
  });

  it("names the tab for the state, over the page's own title", async () => {
    // The app's head lists each page's title; the state's comes first.
    const root = createRootRoute({
      component: () => (
        <>
          <HeadContent />
          <Outlet />
        </>
      ),
    });
    const inbox = createRoute({
      getParentRoute: () => root,
      path: "/",
      head: () => ({ meta: [{ title: "Inbox - amplop" }] }),
      beforeLoad: () => {
        throw new ApiError("http", { method: "GET", status: 503 });
      },
      component: Inbox,
    });
    const router = createRouter({
      routeTree: root.addChildren([inbox]),
      history: createMemoryHistory({ initialEntries: ["/"] }),
      defaultErrorComponent: RouteError,
    });
    await render(<RouterProvider router={router} />);
    await expect
      .element(page.getByRole("heading", { name: "Couldn't load this page" }))
      .toBeVisible();
    await expect.poll(() => document.title).toBe("Couldn't load this page - amplop");
  });
});

/**
 * slowApp returns a router at address, which draws Elsewhere beside its
 * pages, with a page at /settings whose checks never finish, so its loading
 * view stays however long the test takes.
 */
function slowApp(address: string) {
  const root = createRootRoute({
    component: () => (
      <>
        <button type="button">Elsewhere</button>
        <Outlet />
      </>
    ),
  });
  const home = createRoute({ getParentRoute: () => root, path: "/", component: Inbox });
  const slow = createRoute({
    getParentRoute: () => root,
    path: "/settings",
    beforeLoad: () => new Promise(() => {}),
    component: () => <h1>Slow</h1>,
  });
  return createRouter({
    routeTree: root.addChildren([home, slow]),
    history: createMemoryHistory({ initialEntries: [address] }),
    defaultPendingComponent: RoutePending,
    defaultPendingMs: 0,
  });
}

/**
 * agedPage makes performance.now() read as on a page ms old from now on,
 * running on as the real one does.
 *
 * DESIGN: the test page's own age depends on the machine: on a busy one
 * it was once under 300 ms.
 */
function agedPage(ms: number): void {
  const now = performance.now.bind(performance);
  const start = now();
  vi.spyOn(performance, "now").mockImplementation(() => ms + now() - start);
}

describe("RoutePending", () => {
  // On a new page the view shows 300 ms after the page's start; on one
  // over 300 ms old it shows at once, as after a setup check that took
  // over 300 ms.
  it.each([0, 1000])(
    "shows the first load's view 300 ms after the page's start, on a page %i ms old, and leaves focus alone",
    async (age) => {
      agedPage(age);
      const before = performance.now();
      await render(<RouterProvider router={slowApp("/settings")} />);
      const loading = page.getByRole("status");
      await expect.element(loading).toHaveTextContent("Loading...");
      const after = performance.now();
      // The delay of the animation that hides the view until then: what
      // was left of 300 ms when RoutePending first drew, between before
      // and after.
      const [hide] = loading.element().getAnimations();
      const delay = Number(hide?.effect?.getTiming().delay);
      expect(delay).toBeLessThanOrEqual(Math.max(0, firstLoadHiddenMs - before));
      expect(delay).toBeGreaterThanOrEqual(Math.max(0, firstLoadHiddenMs - after));
      expect(document.activeElement).not.toBe(loading.element());
    },
  );

  it("shows a later load's view at once, focus kept where it is shown", async () => {
    const router = slowApp("/");
    await render(<RouterProvider router={router} />);
    await expect.element(page.getByRole("heading", { name: "Inbox" })).toBeVisible();
    page.getByRole("button", { name: "Elsewhere" }).element().focus();

    void router.navigate({ to: "/settings" });
    const loading = page.getByRole("status");
    await expect.element(loading).toBeVisible();
    expect(loading.element().getAnimations()).toHaveLength(0);
    await expect.element(page.getByRole("button", { name: "Elsewhere" })).toHaveFocus();
  });
});

describe("NotFound", () => {
  it("is a section with an h2 in a pane of a page that holds the main", async () => {
    await render(<RouterProvider router={app(() => {}, Pane)} />);

    const heading = page.getByRole("heading", { name: "Page not found", level: 2 });
    await expect.element(heading).toHaveFocus();
    await expect.element(page.getByRole("region", { name: "Page not found" })).toBeInTheDocument();
    expect(document.querySelectorAll("main")).toHaveLength(1);
    expect(document.querySelectorAll("h1")).toHaveLength(1);
  });

  it("names the page and links to the start", async () => {
    await render(<RouterProvider router={app(() => {}, Inbox, "/nope")} />);

    await expect.element(page.getByRole("heading", { name: "Page not found" })).toHaveFocus();
    await expect
      .element(page.getByRole("link", { name: "open amplop's start page" }))
      .toHaveAttribute("href", "/");
    expect(document.title).toBe("Page not found - amplop");
  });
});
