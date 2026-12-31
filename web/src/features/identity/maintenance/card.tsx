import type { ReactElement } from "react";
import { useLiveSessionRead } from "@/api/session";
import { useWatchMaintenance } from "@/api/watch-maintenance";
import { SignedOutLayout } from "@/components/signed-out-layout";
import { SignedOutPage } from "@/components/signed-out-page";
import { Button } from "@/components/ui/button";
import { showSignOutFailed, useSignOut } from "@/features/identity/auth/use-sign-out";

const title = "amplop is under maintenance";
const lead =
  "Only administrators can use amplop for now. " +
  "Keep this tab open, and amplop loads once maintenance ends.";

/**
 * MaintenanceCard stands in for the signed-in app for a member whom
 * maintenance keeps out as it opens, with a way to sign out, e.g. on a shared
 * computer. The tab asks for the end from here (useWatchMaintenance), and the
 * app's route, which draws the card, takes it away once the session no longer
 * says the member is kept out, and while an update shows.
 */
export function MaintenanceCard(): ReactElement {
  // The toast alone says why, as the member menu's: the router draws this card
  // while the page's code or loader is on its way, and the app's route draws
  // another once they came, so words on the card would go with the first one.
  const signOut = useSignOut({ onFailed: showSignOutFailed });
  const session = useLiveSessionRead();
  useWatchMaintenance(session.data?.data.keptOut !== false, session.isFetching);

  return (
    <SignedOutLayout logoLinks={false}>
      {/* React puts it over the route's own title, as UpdatingPage's. */}
      <title>{`${title} - amplop`}</title>
      <SignedOutPage title={title} lead={lead}>
        <Button
          variant="outline"
          // Pending, not disabled: it keeps focus, so a failed sign-out can be
          // tried again with Enter.
          isPending={signOut.isPending}
          working="Signing out..."
          onPress={() => void signOut.press()}
        >
          Sign out
        </Button>
        {signOut.question}
      </SignedOutPage>
    </SignedOutLayout>
  );
}
