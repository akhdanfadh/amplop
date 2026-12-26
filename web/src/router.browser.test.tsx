import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { NotFound, RouteError, RoutePending } from "@/components/route-states";
import { verifyEmailPath } from "@/features/identity/email-verification/path";
import { resetPath } from "@/features/identity/password-reset/path";
import { completePath } from "@/features/identity/registration/path";
import { forgetLinkSecret, linkSecret } from "@/lib/link-secret";
import { getRouter } from "./router";

const testPage = location.href;

/**
 * startAt makes address the test page's own, put back after each test, and
 * starts the app's router there, as a browser that opens address does.
 */
function startAt(address: string) {
  history.replaceState(history.state, "", address);
  getRouter();
}

afterEach(() => {
  history.replaceState(history.state, "", testPage);
  forgetLinkSecret();
});

describe("getRouter", () => {
  it("gives every page the app's states, holding none of the first load's", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    const router = getRouter();
    expect(router.options).toMatchObject({
      defaultPendingMs: 1000,
      defaultPendingMinMs: 0,
      defaultPendingComponent: RoutePending,
      defaultErrorComponent: RouteError,
      defaultNotFoundComponent: NotFound,
    });

    // An address no guard reads the session for: the test page's own, /,
    // would ask whatever server answers the dev proxy.
    router.update({
      ...router.options,
      history: createMemoryHistory({ initialEntries: ["/nope"] }),
    });
    // Once the first load is done, a slow page's view stays at least 500 ms.
    await router.load();
    expect(router.options.defaultPendingMinMs).toBe(500);
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  // A page's test opens the app's router (appRouter), so it waits as
  // the app does; this holds the app's router to the two options.
  it("waits on a visit for a read marked out of date, a preloaded visit too", () => {
    expect(getRouter().options).toMatchObject({
      defaultStaleReloadMode: "blocking",
      defaultPreloadStaleTime: 0,
    });
  });

  it.each([verifyEmailPath, completePath, resetPath])(
    "takes the secret of an emailed link to %s out of the address",
    (path) => {
      startAt(`${path}?from=mail#secret=abc_123`);

      expect(location.pathname + location.search + location.hash).toBe(`${path}?from=mail`);
      expect(linkSecret(path)).toBe("abc_123");
    },
  );

  it("leaves a fragment that holds no secret in the address", () => {
    startAt("/settings/security#two-factor");

    expect(location.pathname + location.hash).toBe("/settings/security#two-factor");
    expect(linkSecret("/settings/security")).toBe("");
  });
});
