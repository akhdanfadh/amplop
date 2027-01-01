import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { failureMessage } from "@/api/problem";
import {
  getGetMaintenanceSettingsQueryKey,
  getListMembersQueryKey,
  getListRestoreEmailsQueryKey,
  useDeactivateMember,
  useReactivateMember,
} from "@/api/generated/amplop";
import { useLiveSession } from "@/api/session";
import type {
  Member,
  PasswordProof,
  ResponseChangedMember,
  ResponseListedMembers,
} from "@/api/generated/model";
import { Address } from "@/components/address";
import { textLinkClass } from "@/components/link-style";
import { SettingsList } from "@/components/settings-list";
import { PasswordDialog, type PasswordQuestion } from "@/features/identity/password-proof/dialog";
import type { ApiError } from "@/api/transport";
import { MemberRow } from "./row";
import { actionWords, changeWords, type MemberAction } from "./text";

/**
 * What a dialog asks before a change of a member, which it sends with the
 * password.
 */
type MemberQuestion = PasswordQuestion<ResponseChangedMember, { id: number; data: PasswordProof }>;

/**
 * MemberList lists every account and deactivates or reactivates members,
 * each change asked for in a dialog that takes the account's password and holds
 * it until the server answers.
 * yourEmail is the signed-in account's address, marked You. Under a list of
 * one, a line leads to Registration.
 *
 * DESIGN: not paged: an amplop is a household or a team.
 */
export function MemberList({
  members,
  yourEmail,
}: {
  members: Member[];
  yourEmail: string;
}): ReactElement {
  const client = useQueryClient();
  const underMaintenance = useLiveSession()?.underMaintenance ?? false;
  const [asked, setAsked] = useState<{ action: MemberAction; member: Member }>();
  const writeOptions = {
    mutation: {
      // Each holds the password it sent, which must not outlive its dialog.
      gcTime: 0,
      // A list read that started before the write could land after it.
      onMutate: () => client.cancelQueries({ queryKey: getListMembersQueryKey(), exact: true }),
      onSuccess: showChanged,
      // Every outcome, a lost answer included, is settled by the server's list.
      // The end of a restore's maintenance depends on whether a member is active,
      // and the emails about a restore list active accounts alone.
      onSettled: () => {
        void client.invalidateQueries({ queryKey: getListMembersQueryKey() });
        void client.invalidateQueries({ queryKey: getGetMaintenanceSettingsQueryKey() });
        void client.invalidateQueries({ queryKey: getListRestoreEmailsQueryKey() });
      },
    },
  };
  const deactivate = useDeactivateMember(writeOptions);
  const reactivate = useReactivateMember(writeOptions);

  // questionOf is what action's dialog asks, while it is the one asked.
  function questionOf(action: MemberAction): MemberQuestion | undefined {
    if (asked?.action !== action) return undefined;
    const { member } = asked;
    const words = actionWords[action];
    const { consequence, reason } = changeWords(action, underMaintenance);
    return {
      title: (
        <>
          {words.action} <Address email={member.email} after="?" />
        </>
      ),
      label: `${words.action} ${member.email}?`,
      text: consequence,
      reason,
      button: words.confirm,
      working: words.working,
      tone: action === "deactivate" ? "destructive" : "default",
      message: (err) => failureOf(err, action, member),
      variables: (currentPassword) => ({ id: member.id, data: { currentPassword } }),
      onDone: () => setAsked(undefined),
    };
  }

  // showChanged puts the member from result into the cached list, so its
  // row is right at once; the reread only confirms it.
  function showChanged(result: ResponseChangedMember): void {
    const saved = result.data.member;
    client.setQueryData<ResponseListedMembers>(getListMembersQueryKey(), (list) =>
      list
        ? {
            ...list,
            data: {
              ...list.data,
              members: list.data.members.map((m) => (m.id === saved.id ? saved : m)),
            },
          }
        : list,
    );
  }

  return (
    <>
      <SettingsList>
        {members.map((member) => (
          <MemberRow
            key={member.id}
            member={member}
            you={member.email === yourEmail}
            onChoose={(action) => setAsked({ action, member })}
          />
        ))}
      </SettingsList>
      {members.length === 1 && (
        <p className="text-muted-foreground">
          Nobody else has joined yet. Choose in{" "}
          <Link to="/settings/registration" className={textLinkClass}>
            Registration
          </Link>{" "}
          whether people can create their own member account.
        </p>
      )}
      <PasswordDialog
        question={questionOf("deactivate")}
        email={yourEmail}
        mutation={deactivate}
        onClose={() => setAsked(undefined)}
      />
      <PasswordDialog
        question={questionOf("reactivate")}
        email={yourEmail}
        mutation={reactivate}
        onClose={() => setAsked(undefined)}
      />
    </>
  );
}

/**
 * failureOf words why action on member failed with err.
 */
function failureOf(err: ApiError, action: MemberAction, member: Member): string {
  const words = actionWords[action];
  return failureMessage(
    err,
    // Repeating an action changes nothing the second time.
    `${member.email} might not have been ${words.done}. Try again.`,
    `Couldn't ${words.verb} ${member.email}.`,
  );
}
