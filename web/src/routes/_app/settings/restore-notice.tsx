import type { ReactElement } from "react";
import { createFileRoute, redirect } from "@tanstack/react-router";
import { RestoreNoticePage } from "@/features/identity/restore-notice/page";

/**
 * What to check after a restore from a backup, for a member who was here before
 * it, and for an administrator until the maintenance it started has ended. The
 * banners about either lead here.
 */
export const Route = createFileRoute("/_app/settings/restore-notice")({
  beforeLoad: ({ cause, context }) => {
    const { role, restoreNotice, maintenanceReason } = context.session;
    // Only as the page opens: one that stays says that maintenance ended.
    if (
      cause !== "stay" &&
      !restoreNotice &&
      !(role === "admin" && maintenanceReason === "restore")
    )
      throw redirect({ to: "/settings", replace: true });
  },
  component: RestoreNoticeRoute,
  head: () => ({ meta: [{ title: "Restored from a backup - amplop" }] }),
});

function RestoreNoticeRoute(): ReactElement {
  return <RestoreNoticePage />;
}
