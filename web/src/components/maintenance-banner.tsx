import type { ReactElement, ReactNode } from "react";
import { Link, useMatchRoute } from "@tanstack/react-router";
import { LockIcon } from "lucide-react";
import { useLiveSessionRead } from "@/api/session";
import { isUpdating, useReadiness } from "@/api/updating";
import { useWatchMaintenance } from "@/api/watch-maintenance";
import { ConditionBanner } from "@/components/banner";
import { textLinkClass } from "@/components/link-style";

const memberWords =
  "amplop is under maintenance, so nothing can be loaded, changed, or sent for now. " +
  "Keep this tab open, and you can go on from here afterwards.";

/**
 * MaintenanceBanner says on every signed-in page that amplop is under
 * maintenance: to a member, whom it keeps out, that the tab goes on by itself;
 * to an administrator, who can use amplop, with a link to the page that ends
 * it. It shows nothing otherwise, and nothing to a member while amplop updates,
 * which the update's banner says. place and covering are SessionEndedBanner's:
 * exactly one of the frame's and the compose window's shows a member's words at
 * a time. An administrator's stand in the frame alone: a link in the window
 * would change the page behind it.
 */
export function MaintenanceBanner({
  place,
  covering,
}: {
  place: "frame" | "window";
  covering: boolean;
}): ReactElement {
  const readiness = useReadiness();
  const read = useLiveSessionRead();
  const keptOut = read.data?.data.keptOut ?? false;
  const reason = read.data?.data.maintenanceReason;
  useWatchMaintenance(keptOut, read.isFetching);

  let words: ReactNode = false;
  // Only a member is kept out, and only a kept-out member is refused.
  if (keptOut || readiness === "maintenance") {
    if (!isUpdating(readiness) && covering === (place === "window")) words = memberWords;
  } else if (place === "frame") {
    if (reason === "restore") words = <AfterRestore />;
    else if (reason === "by-hand") words = <ByHand />;
  }

  return (
    <ConditionBanner tone="warning" label="Maintenance" icon={LockIcon}>
      {words}
    </ConditionBanner>
  );
}

/**
 * AfterRestore is what an administrator reads until a restore's maintenance
 * ends.
 */
function AfterRestore(): ReactElement {
  // A link to the page it is on would do nothing, and Maintenance has the same
  // link itself.
  const match = useMatchRoute();
  const here = match({ to: "/settings/restore-notice" }) || match({ to: "/settings/maintenance" });
  return (
    <>
      amplop is under maintenance after a restore: only administrators can sign in, until one of
      them ends it.
      {!here && (
        <>
          {" "}
          <Link to="/settings/restore-notice" className={textLinkClass}>
            See what to check
          </Link>
          .
        </>
      )}
    </>
  );
}

/**
 * ByHand is what an administrator reads during a maintenance started by hand.
 */
function ByHand(): ReactElement {
  const here = useMatchRoute()({ to: "/settings/maintenance" });
  return (
    <>
      amplop is under maintenance: only administrators can use it, until one of them ends
      maintenance.
      {!here && (
        <>
          {" "}
          <Link to="/settings/maintenance" className={textLinkClass}>
            Open Maintenance
          </Link>
          .
        </>
      )}
    </>
  );
}
