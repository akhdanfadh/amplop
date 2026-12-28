import type { ReactElement } from "react";
import { isSessionEnded } from "@/api/session";
import { useListMembers, type ListMembersQueryResult } from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import { userMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { ReadError } from "@/components/read-error";
import { loadedFreshMs } from "@/api/cached-read";
import { MemberTable } from "./table";
import { accountsAbout, accountsTitle, listReadFailed, membersLead, membersName } from "./text";
import { SettingsPage, SettingsSection } from "@/components/settings-page";

/**
 * MembersPage lists every account on this amplop and deactivates or
 * reactivates members. session is the signed-in member's, and loaded the
 * list its route read before the page drew. The page fills the window and
 * the list scrolls inside it.
 */
export function MembersPage({
  session,
  loaded,
}: {
  session: CurrentSession;
  loaded: ListMembersQueryResult;
}): ReactElement {
  const list = useListMembers({ query: { staleTime: loadedFreshMs } });
  const failure = useReadFailure(list);
  const members = (list.data ?? loaded).data.members;

  return (
    <SettingsPage title={membersName} lead={membersLead} height="fill">
      {/* A failed refresh keeps the list and says why (DESIGN.md "States");
          amplop's own 401 is the session-end rule's. */}
      {failure.error && !isSessionEnded(failure.error) && (
        <div className="py-6 text-sm">
          <ReadError
            message={`${listReadFailed} ${userMessage(failure.error)}`}
            failure={failure}
          />
        </div>
      )}
      <SettingsSection title={accountsTitle} about={accountsAbout} layout="fill">
        <MemberTable members={members} yourEmail={session.email} />
      </SettingsSection>
    </SettingsPage>
  );
}
