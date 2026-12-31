import type { ReactElement } from "react";
import { Link, useMatchRoute } from "@tanstack/react-router";
import { HistoryIcon } from "lucide-react";
import { useLiveSession } from "@/api/session";
import { ConditionBanner } from "@/components/banner";
import { textLinkClass } from "@/components/link-style";
import { DataFrom } from "./data-from";

/**
 * RestoreNoticeBanner says, on every signed-in page, that amplop was restored from a
 * backup and the time its data is from, with a link to the page that says what
 * to check, until the member dismisses it there. It shows nothing for a member
 * with no notice, nor until the maintenance the restore started ends, whose own
 * banner leads there. During one started by hand it shows below that one's.
 */
export function RestoreNoticeBanner(): ReactElement {
  // A link to the page it is on would do nothing.
  const here = useMatchRoute()({ to: "/settings/restore-notice" });
  const session = useLiveSession();
  const notice = session?.restoreNotice;
  const isShown = notice && notice.dismissedAt === null && session?.maintenanceReason !== "restore";

  return (
    <ConditionBanner tone="info" label="Restored from a backup" icon={HistoryIcon}>
      {isShown && (
        <>
          amplop was restored from a backup and went back to how it was <DataFrom notice={notice} />
          .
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
