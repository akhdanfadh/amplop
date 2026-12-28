import { createFileRoute, redirect } from "@tanstack/react-router";
import { signedOutHere } from "@/api/other-tabs";
import { readSession } from "@/api/session";
import { keptSignedOut } from "@/api/session-end";

/**
 * Pages only for visitors without a session: sign-in, password reset,
 * registration. A signed-in member goes to their mail instead.
 */
export const Route = createFileRoute("/_auth/_signed-out")({
  beforeLoad: async ({ context }) => {
    // A page kept signed out to copy from still holds the session it read;
    // the member came here to sign in again.
    if (keptSignedOut()) return;
    // The member just signed out in this tab, so nobody is signed in.
    if (signedOutHere()) return;
    // A failed check shows the page: signing in reports the server's state
    // itself, and a broken check must not lock anyone out.
    const session = await readSession(context.queryClient).catch(() => undefined);
    if (session) throw redirect({ to: "/", replace: true });
  },
});
