import type { ReactElement } from "react";
import { Link, useMatchRoute } from "@tanstack/react-router";
import { LockIcon } from "lucide-react";
import { useLiveSession } from "@/api/session";
import { ConditionBanner } from "@/components/banner";
import { textLinkClass } from "@/components/link-style";

/**
 * MaintenanceBanner says on every signed-in page, to an administrator, that
 * amplop is under maintenance, with a link to the page that says what to check
 * and ends it. It shows nothing to a member, and nothing when there is no
 * maintenance.
 */
export function MaintenanceBanner(): ReactElement {
  // A link to the page it is on would do nothing.
  const here = useMatchRoute()({ to: "/settings/restore-notice" });
  const session = useLiveSession();
  const shown = session?.role === "admin" && session.underMaintenance;

  return (
    <ConditionBanner tone="warning" label="Maintenance" icon={LockIcon}>
      {shown && (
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
      )}
    </ConditionBanner>
  );
}
