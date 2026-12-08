import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { signInSearch } from "@/features/identity/auth/search";
import { SignInPage } from "@/features/identity/auth/sign-in-page";

export const Route = createFileRoute("/_auth/_signed-out/sign-in")({
  validateSearch: signInSearch,
  component: SignIn,
  head: () => ({ meta: [{ title: "Sign in to amplop" }] }),
});

function SignIn(): ReactElement {
  return <SignInPage redirect={Route.useSearch().redirect} />;
}
