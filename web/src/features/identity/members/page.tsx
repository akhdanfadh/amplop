import type { ReactElement } from "react";
import { useListMembers, type ListMembersQueryResult } from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import { useReadFailure } from "@/api/read-failure";
import { RefreshError } from "@/components/refresh-error";
import { loadedFreshMs } from "@/api/cached-read";
import { MemberList } from "./list";
import { membersName } from "./text";
import { SettingsPage, SettingsSection } from "@/components/settings-page";

/**
 * MembersPage lists every account on this amplop and deactivates or
 * reactivates members. session is the signed-in member's, and loaded the
 * list its route read before the page drew.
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
    <SettingsPage title={membersName} lead="Everyone with a member account on this amplop.">
      <RefreshError message="Couldn't refresh the member list." failure={failure} />
      <SettingsSection
        title="Member list"
        about="A deactivated member can't sign in, and their mail stops syncing and sending. Administrators can't be deactivated."
      >
        <MemberList members={members} yourEmail={session.email} />
      </SettingsSection>
    </SettingsPage>
  );
}
