import {
  createContext,
  use,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import {
  Link,
  SearchParamError,
  useRouter,
  useRouterState,
  type ErrorComponentProps,
} from "@tanstack/react-router";
import { cn } from "@/lib/cn";
import {
  arriveAt,
  canHoldFocus,
  giveFocus,
  nothingHasFocus,
  untouched,
  useFocusHome,
} from "@/lib/focus-home";
import { userMessage } from "@/api/problem";
import { isShown, useReadiness } from "@/api/updating";
import { ApiError } from "@/api/transport";
import { ReadError } from "@/components/read-error";
import { Button, buttonVariants } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { textLinkClass } from "@/components/link-style";
import { InsideLayout, SignedOutLayout } from "@/components/signed-out-layout";
import { SignedOutPage } from "@/components/signed-out-page";
import { UpdatingPage } from "@/components/updating-page";
import { isSessionEnded } from "@/api/session";
import { SignInAgain } from "./session-ended-banner";

/**
 * StateRegion says where a route state shows: "page" in place of a whole
 * page, or "pane" in a pane of a page that holds its own main and h1, e.g.
 * the mail reading pane beside the list.
 */
export const StateRegion = createContext<"page" | "pane">("page");

/**
 * StatePage is the body of a state that replaces a page, or a pane in one:
 * title as the tab's title and as a heading, where its keyboard starts, then
 * children, e.g. a feature's own not found, such as a label gone. A whole
 * page with no layout around it is a card of the signed-out pages, its text
 * centred and its button as wide as the card.
 */
export function StatePage({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}): ReactElement {
  const region = use(StateRegion);
  const insideLayout = use(InsideLayout);
  const headingId = useId();
  const headingRef = useRef<HTMLHeadingElement>(null);
  const stateRef = useRef<HTMLElement>(null);
  useFocusHome(stateRef, () => headingRef.current);
  // A screen reader starts reading at the heading. In place of a page in a
  // frame the frame decides (useArrival): a control the member went to while
  // the page loaded keeps focus. A pane's row was opened to be read, so its
  // title takes focus from any control but those arriveAt leaves alone.
  useEffect(() => {
    if (region === "page" && !nothingHasFocus()) return;
    arriveAt(headingRef.current);
  }, [region]);

  const className =
    "mx-auto flex w-full max-w-lg flex-col gap-4 px-4 py-8 wrap-anywhere sm:px-6 sm:py-12";
  const heading = {
    ref: headingRef,
    id: headingId,
    tabIndex: -1,
    className: "text-2xl font-semibold",
  };
  // With nothing of amplop's around it, the card says whose page this is. With
  // no link on its logo, a crash's card does not need the router.
  if (region === "page" && !insideLayout) {
    return (
      <SignedOutLayout logoLinks={false}>
        <title>{`${title} - amplop`}</title>
        <div className="text-center text-balance">
          {/* Its title takes focus as the card opens, and no control of the
              card goes while it stays, so the card needs no home for focus. */}
          <SignedOutPage title={title}>{children}</SignedOutPage>
        </div>
      </SignedOutLayout>
    );
  }
  // A page has one main landmark and one h1, which a pane's page holds.
  if (region === "pane") {
    return (
      <section ref={stateRef} className={className} aria-labelledby={headingId}>
        <title>{`${title} - amplop`}</title>
        <h2 {...heading}>{title}</h2>
        {children}
      </section>
    );
  }
  return (
    <main ref={stateRef} className={className}>
      {/* React puts it in the head, and takes it out when the state ends. */}
      <title>{`${title} - amplop`}</title>
      <h1 {...heading}>{title}</h1>
      {children}
    </main>
  );
}

/**
 * firstLoadHiddenMs is how long the first load's loading view stays hidden,
 * from the page's start (DESIGN.md "States").
 */
export const firstLoadHiddenMs = 300;

/**
 * RoutePending is shown while a page waits for what it needs before it
 * can draw, e.g. the session check. The router shows it after its
 * defaultPendingMs, or at once after Try again. moment says which load it is
 * part of: the app's "first-load", the setup check's included, or a "later"
 * one; the router's own says by default. A "pane" that loads by itself, which
 * nothing has timed, hides it for its first 300 ms, as does the window while
 * sign-in opens after a Sign out or an ended session. Once amplop's update
 * shows, it is the UpdatingPage where no layout's banner says so.
 */
export function RoutePending({
  moment,
}: {
  moment?: "first-load" | "later" | "pane";
}): ReactElement {
  const routerFirstLoad = useRouterState({
    select: (state) => state.resolvedLocation === undefined,
  });
  // TanStack shows the first load's view at once (router.tsx), so CSS
  // hides it for 300 ms instead.
  const firstLoad = moment === undefined ? routerFirstLoad : moment === "first-load";
  // The router's first-load view appears only once the setup check's ends,
  // so its 300 ms count from the page's start, as the setup check's do:
  // one loading period, which a fresh 300 ms would blank in the middle.
  // The setup check's view keeps CSS's own count, which starts as the
  // prerendered page is read.
  const [hiddenMs] = useState(() =>
    moment === undefined && routerFirstLoad
      ? Math.max(0, firstLoadHiddenMs - performance.now())
      : undefined,
  );
  const statusRef = useRef<HTMLOutputElement>(null);
  // The control that held focus went with its page, e.g. Try again: React
  // hides that page (display: none) until the new one is ready. The status
  // takes focus, so a screen reader hears it and Tab goes on from here, also
  // where no frame is around it to take it. Focus on anything still shown stays
  // put, and the first load has nothing to keep. Before any press the page's
  // box takes focus instead (arriveIn): from here it would go to the page's
  // title, with a ring. A layout effect comes before the page's box takes what
  // was lost (useFocusHome).
  useLayoutEffect(() => {
    if (firstLoad || untouched()) return;
    if (statusRef.current && !canHoldFocus(document.activeElement)) giveFocus(statusRef.current);
  }, [firstLoad]);

  const insideLayout = use(InsideLayout);
  const readiness = useReadiness();
  if (!insideLayout && isShown(readiness)) return <UpdatingPage stage={readiness} />;

  return (
    <div className="flex flex-1 items-center justify-center p-8 text-muted-foreground">
      {/* No larger than its words: a ring round the whole page would lie
          off the screen. */}
      <output
        ref={statusRef}
        tabIndex={-1}
        className={cn(
          "flex items-center gap-2",
          (firstLoad || moment === "pane") && "pending-delay",
        )}
        style={hiddenMs === undefined ? undefined : { animationDelay: `${hiddenMs}ms` }}
      >
        <Spinner />
        Loading...
      </output>
    </div>
  );
}

/**
 * FailedRead replaces a page whose read failed: what failed and that
 * nothing saved is lost, error's request reference, and Try again, which
 * runs onRetry. The caller swaps it for its pending view at once, so there
 * is no second press to block.
 */
export function FailedRead({
  error,
  onRetry,
}: {
  error: ApiError;
  onRetry: () => void;
}): ReactElement {
  return (
    <StatePage title="Couldn't load this page">
      <ReadError
        message={`${userMessage(error)} Nothing you saved is lost.`}
        failure={{ error, retrying: false, retry: onRetry }}
        placement="whole-page"
      />
    </StatePage>
  );
}

/**
 * RouteError replaces a page that failed: a read it needs (an ApiError),
 * with Try again, which runs the page's checks again, or Sign in when the
 * read found the session ended (amplop's own 401); an address whose
 * search parameters its route refuses, as Page not found; or its own code,
 * with Reload.
 */
export function RouteError({ error }: ErrorComponentProps): ReactElement {
  const router = useRouter();

  // The address leads to no page, e.g. an old link's ?account=abc; Reload
  // would load the same address and fail again.
  if (error instanceof SearchParamError) {
    return <NotFound />;
  }
  if (isSessionEnded(error)) {
    return <SignedOut />;
  }
  if (error instanceof ApiError) {
    return <FailedRead error={error} onRetry={() => void router.invalidate()} />;
  }
  return <CrashScreen />;
}

/**
 * CrashScreen replaces a page, or the whole app when the code around the
 * pages failed: reloading starts it afresh, and the start page is the way
 * out when the same page fails every time.
 */
export function CrashScreen(): ReactElement {
  return (
    <StatePage title="This page stopped working">
      <p>amplop ran into a problem it didn&apos;t expect. Nothing you saved is lost.</p>
      <Button
        type="button"
        variant="outline"
        // As wide as the card where the state is one (StatePage).
        className="w-fit in-data-[slot=card]:w-full"
        onPress={() => window.location.reload()}
      >
        Reload
      </Button>
      <p>
        If it happens again,{" "}
        <a
          // A page load, not the router, for a fresh start after a crash.
          href="/"
          className={textLinkClass}
        >
          open amplop&apos;s start page
        </a>
        .
      </p>
    </StatePage>
  );
}

/**
 * SignedOut replaces a page that could not load because the session ended
 * while another part of the app, e.g. the compose window, kept work to
 * copy, or while a Sign out waits for its answer: Try again would fail the
 * same way, so it offers sign-in, which returns here.
 */
function SignedOut(): ReactElement {
  return (
    <StatePage title="You're signed out">
      <p>This page can&apos;t load until you sign in again.</p>
      <SignInAgain className={cn(buttonVariants({ variant: "outline" }), "w-fit")}>
        Sign in
      </SignInAgain>
    </StatePage>
  );
}

/**
 * NotFound is shown for an address amplop has no page for, e.g. a mistyped
 * one or a link to something removed.
 */
export function NotFound(): ReactElement {
  return (
    <StatePage title="Page not found">
      <p>
        There&apos;s no page at this address. Check it for typing mistakes, or{" "}
        <Link to="/" className={textLinkClass}>
          open amplop&apos;s start page
        </Link>
        .
      </p>
    </StatePage>
  );
}
