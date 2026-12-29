import type { ReactElement } from "react";
import { MailXIcon } from "lucide-react";
import { useGetCurrentSession, useListConnectedAccounts } from "@/api/generated/amplop";
import { ConditionBanner } from "@/components/banner";
import { loadedFreshMs } from "@/api/cached-read";
import { idleRefresh } from "./sync";
import { syncStoppedText } from "./text";

/**
 * SyncStopped says, on every signed-in page, that amplop has stopped getting
 * new mail for every account, while the accounts list says syncing stopped
 * on this amplop, and nothing otherwise: before its first read answers, and
 * after a failed read, it keeps the last answer. It reads the list again
 * every minute, as Connected accounts does when nothing moves, so it
 * follows a stop or a recovery on any page. Only an administrator can fix
 * it, so the words differ by role.
 */
export function SyncStopped(): ReactElement {
  // The frame's own session read, so this adds no request.
  const session = useGetCurrentSession({
    query: { refetchOnMount: false, refetchOnReconnect: false },
  }).data?.data;
  // A list a loader just read, e.g. mail's or this page's, counts as fresh.
  const list = useListConnectedAccounts({
    query: { staleTime: loadedFreshMs, refetchInterval: idleRefresh },
  });

  return (
    <ConditionBanner tone="warning" label={syncStoppedText.label} icon={MailXIcon}>
      {list.data?.data.syncStopped &&
        (session?.role === "admin" ? syncStoppedText.admin : syncStoppedText.member)}
    </ConditionBanner>
  );
}
