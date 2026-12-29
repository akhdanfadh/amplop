import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import type { QueryClient } from "@tanstack/react-query";
import {
  HeadContent,
  Outlet,
  Scripts,
  createRootRouteWithContext,
  useRouter,
  type NavigateOptions,
  type ToOptions,
} from "@tanstack/react-router";
import { I18nProvider, RouterProvider, type LinkProps } from "react-aria-components";
import appCss from "../styles.css?url";
import pressableCss from "../react-aria-pressable.css?url";
import inputOtpCss from "../components/ui/input-otp.css?url";
import { AppShell } from "@/app/app-shell";
import { RoutePending } from "@/components/route-states";
import { UpdatingPage } from "@/components/updating-page";
import { Toaster } from "@/components/ui/toast";
import { onAccountDataClear } from "@/api/account-data";
import { usePresence } from "@/api/presence";
import { isShown, useReadiness } from "@/api/updating";
import type { ComposeStore } from "@/features/mail/outgoing-messages/compose-store";
import { themeScript } from "@/lib/theme";

/**
 * A link to something that is not a page of the app, written as the
 * browser reads it: another site, an email address, a place on this page,
 * or a file the server sends, e.g. an attachment under /api/.
 */
type ExternalHref =
  | `http://${string}`
  | `https://${string}`
  | `mailto:${string}`
  | `#${string}`
  | `/api/${string}`;

/**
 * A destination in the app as TanStack Router's options, checked against
 * its routes. Write it with TanStack's linkOptions, e.g.
 * linkOptions({ to: "/mail/outbox/$id", params: { id } }): a type written
 * once here cannot tell which route a link means, so a bare object is
 * checked for its route's name and its params' names, not for params it
 * lacks.
 * NOTE: every option of ToOptions is optional, so TypeScript would take
 * any string for it; requiring to makes a path written as a string, which
 * nothing checks, a type error.
 */
type AppHref = ToOptions & { to: NonNullable<ToOptions["to"]> };

declare module "react-aria-components" {
  /**
   * What React Aria's links take (React Aria's TanStack Router setup,
   * https://react-aria.adobe.com/routing): an AppHref or an ExternalHref;
   * and the router's own options, e.g. replace.
   */
  interface RouterConfig {
    href: AppHref | ExternalHref;
    routerOptions: Omit<NavigateOptions, keyof ToOptions>;
  }
}

type Href = NonNullable<LinkProps["href"]>;
type RouterOptions = NonNullable<LinkProps["routerOptions"]>;

/**
 * RouterContext is what every route's beforeLoad and loader receive.
 */
type RouterContext = {
  /**
   * The app's query cache, which route guards read the session from.
   */
  queryClient: QueryClient;
  /**
   * The compose window's owner, which /compose opens before redirecting.
   */
  compose: ComposeStore;
  /**
   * Opens the start page as a new document, in place of the address the tab
   * has, once its member is gone (startOver).
   */
  openStartPage: () => void;
};

export const Route = createRootRouteWithContext<RouterContext>()({
  head: () => ({
    meta: [
      { charSet: "utf-8" },
      { name: "viewport", content: "width=device-width, initial-scale=1" },
      { title: "amplop" },
    ],
    // A <link> in the prerendered shell, so the page never shows unstyled.
    links: [
      // React Aria skips its own copy of this rule when it finds the id;
      // the file says why. First, as React Aria would place its copy, so
      // the app's touch-* utilities override it.
      { rel: "stylesheet", href: pressableCss, id: "react-aria-pressable-style" },
      { rel: "stylesheet", href: appCss },
      // input-otp skips its own inline copy when it finds the id; the
      // comment in src/components/ui/input-otp.tsx says why it sits here.
      { rel: "stylesheet", href: inputOtpCss, id: "input-otp-style" },
      // The ICO first, for browsers without SVG icons; a browser with them
      // takes the SVG, whose colour follows the browser's theme. Each href
      // starts with BASE_URL, so the demo under /demo/ finds the files too.
      { rel: "icon", href: `${import.meta.env.BASE_URL}favicon.ico`, sizes: "32x32" },
      { rel: "icon", href: `${import.meta.env.BASE_URL}favicon.svg`, type: "image/svg+xml" },
    ],
    // In the prerendered shell's head, so the page never shows the wrong
    // theme first. The server's Content-Security-Policy allows the shell's
    // inline scripts by hash.
    scripts: [{ children: themeScript }],
  }),
  shellComponent: RootDocument,
  component: Root,
});

/**
 * The HTML document around every route. The build prerenders it once into
 * the static shell; the browser fills in the matched route.
 */
function RootDocument({ children }: { children: ReactNode }) {
  return (
    // The head script sets the class before React starts.
    <html lang="en" suppressHydrationWarning>
      <head>
        <HeadContent />
      </head>
      <body>
        <AppShell>{children}</AppShell>
        <Scripts />
      </body>
    </html>
  );
}

/**
 * useCovered hides everything on screen while covered, dialogs and toasts
 * included, which are drawn outside the page, and gives focus back after. It
 * returns whether the page is hidden, so the cover may be drawn.
 *
 * DESIGN: in two steps, so what had focus is noted before a title on the cover
 * takes it. React draws a state set in a layout effect before the browser
 * paints (https://react.dev/reference/react/useLayoutEffect), so no frame shows
 * the page.
 */
function useCovered(covered: boolean): boolean {
  const [hidden, setHidden] = useState(false);
  useLayoutEffect(() => {
    if (!covered) return undefined;
    const focused = document.activeElement;
    const html = document.documentElement;
    // Without transitions (styles.css): a dialog's own would hide it late,
    // and show it too late to take focus.
    html.toggleAttribute("data-covered", true);
    document.body.classList.add("invisible");
    // oxlint-disable-next-line react/set-state-in-effect -- the cover is to come only after this step.
    setHidden(true);
    return () => {
      setHidden(false);
      document.body.classList.remove("invisible");
      if (focused instanceof HTMLElement) focused.focus({ preventScroll: true });
      html.removeAttribute("data-covered");
    };
  }, [covered]);
  return covered && hidden;
}

/**
 * Root wraps every page in what the whole app shares: React Aria's words
 * and direction, its links navigating through the router, and the one
 * toast region.
 */
function Root(): ReactElement {
  const router = useRouter();
  // A page the router keeps loaded, e.g. a label's name from its loader,
  // is one member's data too: it ends with theirs.
  useEffect(() => onAccountDataClear(() => router.clearCache()), [router]);
  // Once this tab's member is gone (watchOtherTabs) no page is drawn, and
  // only then does the start page open, so no leave warning is left to ask.
  const presence = usePresence();
  useEffect(() => {
    if (presence === "gone") router.options.context.openStartPage();
  }, [presence, router]);
  const readiness = useReadiness();
  const covered = useCovered(presence === "asking" || presence === "unreached");
  const signInOpens = presence === "signed-out" || presence === "session-ended";
  // React Aria components with an href, e.g. a sidebar item, open it in the
  // app instead of loading the page again.
  const navigate = useCallback(
    (href: Href, options?: RouterOptions) => {
      // React Aria hands over only links within this site; a string one
      // is a place on the page or a file the server sends, which the
      // browser opens itself.
      if (typeof href === "string") {
        window.location.assign(href);
        return;
      }
      void router.navigate({ ...href, ...options });
    },
    [router],
  );
  // The address the link's <a> shows, e.g. for opening it in a new tab,
  // built as TanStack's own Link builds it.
  const toHref = useCallback(
    (href: Href) =>
      typeof href === "string"
        ? href
        : router.history.createHref(router.buildLocation(href).publicHref),
    [router],
  );

  return (
    // React Aria would otherwise take the browser's language: its own
    // words, e.g. a toast's Close, and its direction, which reverses arrow
    // keys, would not match amplop's English.
    <I18nProvider locale="en-US">
      <RouterProvider navigate={navigate} useHref={toHref}>
        {/* A column the height of the window, so a page or the pending
            view can fill it. */}
        <div className="flex min-h-svh flex-col">
          {/* Sign-in is opening, and the page before it has gone. */}
          {signInOpens && <RoutePending moment="pane" />}
          {presence !== "gone" && !signInOpens && <Outlet />}
        </div>
        <Toaster />
        {/* Over everything: a part that sets its own visibility, e.g. the
            sidebar's divider, would show through. A layer of its own for
            useFocusHome: "Loading..." takes focus when nothing has it, once the
            member has pressed something, and in the page's layer it would take
            the place of the control that focus goes back to, e.g. once the
            compose window closes. While amplop updates, the card says so, in
            place of words that amplop can't be reached. The grid's one row
            fills the window and grows with a taller card, whose layout, with a
            minimum height of its own, would else end with the window. */}
        {covered && (
          <div
            data-layer=""
            className="visible fixed inset-0 z-70 grid pending-delay auto-rows-[minmax(max-content,1fr)] overflow-auto bg-background"
          >
            {presence === "asking" ? (
              <RoutePending />
            ) : isShown(readiness) ? (
              <UpdatingPage stage={readiness} />
            ) : (
              <p role="alert" className="m-auto max-w-prose p-8 text-center text-muted-foreground">
                Can&apos;t reach amplop to check who&apos;s signed in. Keep this tab open: it tries
                again by itself.
              </p>
            )}
          </div>
        )}
      </RouterProvider>
    </I18nProvider>
  );
}
