import type { ReactElement } from "react";
import { createFileRoute, redirect } from "@tanstack/react-router";
import { getListRestoreEmailsQueryOptions } from "@/api/generated/amplop";
import { cachedRead } from "@/api/cached-read";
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
  // Read first, so the section on the emails does not move what stands below it
  // as it comes. A failed read is the section's to say.
  loader: async ({ context: { queryClient, session } }) => {
    if (session.role !== "admin" || !session.restoreNotice) return;
    // The page has no such section before that maintenance ends.
    if (session.maintenanceReason === "restore") return;
    // Tried even when the browser reports offline, so it never waits for the
    // connection.
    await cachedRead(queryClient, {
      ...getListRestoreEmailsQueryOptions(),
      networkMode: "always",
    }).catch(() => undefined);
  },
  component: RestoreNoticeRoute,
  head: () => ({ meta: [{ title: "Restored from a backup - amplop" }] }),
});

function RestoreNoticeRoute(): ReactElement {
  return <RestoreNoticePage />;
}
