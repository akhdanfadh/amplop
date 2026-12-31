import type { ReactElement } from "react";
import { Outlet, createFileRoute, redirect } from "@tanstack/react-router";
import { getGetSystemEmailQueryOptions } from "@/api/generated/amplop";
import { cachedRead } from "@/api/cached-read";
import { heldSession, readSession } from "@/api/session";
import { ComposeWindow } from "@/features/mail/outgoing-messages/compose-window";
import { ComposeProvider, useCompose } from "@/features/mail/outgoing-messages/compose-store";

/**
 * The signed-in part of amplop: mail and settings. Before any of it draws,
 * a visitor without a session goes to sign-in, which brings them back
 * here afterwards, and an administrator without two-factor authentication
 * goes to set it up. That is the app's choice alone: the server refuses such
 * a session nothing, and the guard goes with #293's second part.
 */
export const Route = createFileRoute("/_app")({
  component: SignedIn,
  beforeLoad: async ({ cause, context, location }) => {
    // Only once the app is open can a message be lost by turning away. A
    // preload draws nothing, and only the open app asks for one.
    const session = await (cause === "enter" ? readSession : heldSession)(context.queryClient);
    if (!session)
      throw redirect({ to: "/sign-in", search: { redirect: location.href }, replace: true });
    if (session.totpRequired) throw redirect({ to: "/two-factor-setup", replace: true });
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
 * SignedIn draws the signed-in page, then the compose window, which stays
 * while the member moves between pages.
 */
function SignedIn(): ReactElement {
  const { compose } = Route.useRouteContext();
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
