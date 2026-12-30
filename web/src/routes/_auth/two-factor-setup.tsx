import type { ReactElement } from "react";
import { createFileRoute, redirect } from "@tanstack/react-router";
import { readSession } from "@/api/session";
import { TwoFactorSetupPage } from "@/features/identity/totp/two-factor-setup-page";
import { setUpName } from "@/features/identity/totp/text";

/**
 * The app sends an administrator without two-factor authentication here to
 * set it up, a signed-out style card with nothing else to reach. The server
 * refuses them nothing, and the guard goes with #293's second part. Without
 * a session the page is sign-in's; with two-factor on, the app's.
 */
export const Route = createFileRoute("/_auth/two-factor-setup")({
  beforeLoad: async ({ context }) => {
    const session = await readSession(context.queryClient);
    if (!session) throw redirect({ to: "/sign-in", replace: true });
    if (!session.totpRequired) throw redirect({ to: "/", replace: true });
    return { session };
  },
  component: TwoFactorSetup,
  head: () => ({ meta: [{ title: `${setUpName} - amplop` }] }),
});

function TwoFactorSetup(): ReactElement {
  return <TwoFactorSetupPage session={Route.useRouteContext().session} />;
}
