import { useState, type ReactElement } from "react";
import { Outlet, createFileRoute, redirect } from "@tanstack/react-router";
import { getGetSystemEmailQueryOptions } from "@/api/generated/amplop";
import { cachedRead } from "@/api/cached-read";
import { heldSession, readSession, useSignedInSession } from "@/api/session";
import { isShown, useReadiness } from "@/api/updating";
import { RoutePending } from "@/components/route-states";
import { ComposeWindow } from "@/features/mail/outgoing-messages/compose-window";
import { ComposeProvider, useCompose } from "@/features/mail/outgoing-messages/compose-store";
import { MaintenanceCard } from "@/features/identity/maintenance/card";

/**
 * The signed-in part of amplop: mail and settings. Before any of it draws,
 * a visitor without a session goes to sign-in, which brings them back
 * here afterwards.
 */
export const Route = createFileRoute("/_app")({
  component: SignedIn,
  pendingComponent: Opening,
  beforeLoad: async ({ cause, context, location }) => {
    // Only once the app is open can a message be lost by turning away. A
    // preload draws nothing, and only the open app asks for one.
    const session = await (cause === "enter" ? readSession : heldSession)(context.queryClient);
    if (!session)
      throw redirect({ to: "/sign-in", search: { redirect: location.href }, replace: true });
    return { session };
  },
  // An administrator's banners about system email (SetupReminder,
  // SystemEmailChanged) need it before the page first draws, or they would
  // appear later and push the page down. They are only notices: a failed
  // read leaves them out and the page draws anyway.
  //
  // DESIGN: a first read that hangs holds the first draw until the request
  // times out (requestTimeoutMs), as a page's own read does. Accepted for an
  // administrator alone; reopened by a report of a slow first load.
  loader: async ({ context }) => {
    const options = getGetSystemEmailQueryOptions();
    // Only the page load's first try: after it, answered or not, the
    // banners' own query keeps it current, and waiting here could join a
    // reread paused until the connection returns.
    if (
      context.session.role !== "admin" ||
      context.queryClient.getQueryState(options.queryKey) !== undefined
    )
      return;
    // Tried even when the browser reports offline, so it never waits for
    // the connection.
    await cachedRead(context.queryClient, { ...options, networkMode: "always" }).catch(
      () => undefined,
    );
  },
});

/**
 * Opening is the signed-in app before it can draw: for the router, which shows
 * it here only as the app opens, since a later page waits inside SignedIn, and
 * for SignedIn. A member whom maintenance keeps out meets MaintenanceCard, but
 * for the time that an update shows, whose words take its place.
 */
function Opening(): ReactElement {
  const readiness = useReadiness();
  const keptOut = useSignedInSession()?.keptOut;
  const isCard = readiness === "maintenance" || (keptOut && !isShown(readiness));
  return isCard ? <MaintenanceCard /> : <RoutePending />;
}

/**
 * SignedIn draws the signed-in page, then the compose window, which stays
 * while the member moves between pages. A member whom maintenance keeps out as
 * it mounts meets Opening in their place, until the session read no longer says
 * so.
 */
function SignedIn(): ReactElement {
  const { compose, session } = Route.useRouteContext();
  // Decided once, when nothing can be typed yet: a card in place of an open
  // page would drop what is written there.
  const [waiting, setWaiting] = useState(() => session.keptOut);
  const now = useSignedInSession();
  if (waiting && now && !now.keptOut) setWaiting(false);
  if (waiting) return <Opening />;
  return (
    <ComposeProvider value={compose}>
      <PageBehindWindow />
      <ComposeWindow />
    </ComposeProvider>
  );
}

/**
 * PageBehindWindow is the page, inert while the compose window covers it,
 * full screen, so neither focus nor a screen reader reaches what is hidden.
 */
function PageBehindWindow(): ReactElement {
  const { state } = useCompose();
  return (
    <div inert={state.covering} className="contents">
      <Outlet />
    </div>
  );
}
