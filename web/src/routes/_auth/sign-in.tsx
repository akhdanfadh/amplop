import type { ReactElement } from "react";
import { createFileRoute, redirect } from "@tanstack/react-router";
import { signedOutHere } from "@/api/presence";
import { readSession } from "@/api/session";
import { keptSignedOut } from "@/api/session-end";
import { signInSearch } from "@/features/identity/auth/search";
import { SignInPage } from "@/features/identity/auth/sign-in-page";

/**
 * Sign-in: a signed-in member who opens its address goes to their mail
 * instead, unless they pressed a way to sign in (signInAsked).
 */
export const Route = createFileRoute("/_auth/sign-in")({
  validateSearch: signInSearch,
  beforeLoad: async ({ context, search }) => {
    // Whoever pressed a way to sign in may have another account than the one
    // signed in here: the form opens, and does not say so.
    if (search.prompt === "login") return;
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
  component: SignIn,
  head: () => ({ meta: [{ title: "Sign in to amplop" }] }),
});

function SignIn(): ReactElement {
  return <SignInPage redirect={Route.useSearch().redirect} />;
}
