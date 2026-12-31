import type { ReactElement } from "react";
import { createFileRoute, redirect } from "@tanstack/react-router";
import { RestoreNoticePage } from "@/features/identity/restore-notice/page";

/**
 * What to check after a restore from a backup, for an administrator while
 * amplop is under maintenance. The maintenance banner leads here.
 */
export const Route = createFileRoute("/_app/settings/restore-notice")({
  beforeLoad: ({ cause, context }) => {
    const { role, underMaintenance } = context.session;
    // Only as the page opens: one that stays says that maintenance ended.
    if (cause !== "stay" && !(role === "admin" && underMaintenance))
      throw redirect({ to: "/settings", replace: true });
  },
  component: RestoreNoticeRoute,
  head: () => ({ meta: [{ title: "Restored from a backup - amplop" }] }),
});

function RestoreNoticeRoute(): ReactElement {
  return <RestoreNoticePage />;
}
