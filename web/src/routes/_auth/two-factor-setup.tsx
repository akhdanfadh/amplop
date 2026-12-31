import type { ReactElement } from "react";
import { createFileRoute, redirect } from "@tanstack/react-router";
import { readSession } from "@/api/session";
import { offerSearch } from "@/features/identity/totp/search";
import { readStatusOnce } from "@/features/identity/totp/show-status";
import { TwoFactorSetupPage } from "@/features/identity/totp/two-factor-setup-page";
import { turnOnName } from "@/features/identity/totp/text";

/**
 * The two-factor offer, where a sign-in that the password alone completed
 * leads, and so does setup: a card on the way to the page the sign-in was for.
 * It shows while amplop offers it to the account (the status's offered) and
 * maintenance does not keep the account out, and otherwise goes on to that page.
 */
export const Route = createFileRoute("/_auth/two-factor-setup")({
  validateSearch: offerSearch,
  beforeLoad: async ({ context: { queryClient }, search }) => {
    // An offer holds nobody: where the status can't be read, the page the
    // member came for opens, and the offer comes again at the next sign-in.
    const offered = readStatusOnce(queryClient).then(
      ({ data }) => data.offered,
      () => false,
    );
    const session = await readSession(queryClient);
    if (!session) throw redirect({ to: "/sign-in", search, replace: true });
    // Nor does an offer hold a member whom maintenance keeps out, whose status
    // read waits for its end: the app says why.
    if (session.keptOut || !(await offered))
      throw redirect({ href: search.redirect ?? "/", replace: true });
    return { session };
  },
  component: TwoFactorSetup,
  head: () => ({ meta: [{ title: `${turnOnName} - amplop` }] }),
});

function TwoFactorSetup(): ReactElement {
  return (
    <TwoFactorSetupPage
      session={Route.useRouteContext().session}
      redirect={Route.useSearch().redirect}
    />
  );
}
