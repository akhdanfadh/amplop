import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { failureMessage, writeFailure } from "@/api/problem";
import {
  getListMembersQueryKey,
  useDeactivateMember,
  useReactivateMember,
} from "@/api/generated/amplop";
import { useLiveSession } from "@/api/session";
import type { Member, ResponseChangedMember, ResponseListedMembers } from "@/api/generated/model";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Address } from "@/components/address";
import { textLinkClass } from "@/components/link-style";
import { SettingsList } from "@/components/settings-list";
import { PasswordDialog } from "@/features/identity/password-proof/dialog";
import type { ApiError } from "@/api/transport";
import { MemberRow } from "./row";
import { actionWords, reactivationWords, type MemberAction } from "./text";

/**
 * MemberList lists every account and deactivates or reactivates members,
 * each change confirmed and held in a dialog until the server answers; a
 * reactivation's dialog asks for the account's password.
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
      // A reactivation holds the password it sent, which must not outlive its
      // dialog.
      gcTime: 0,
      // A list read that started before the write could land after it.
      onMutate: () => client.cancelQueries({ queryKey: getListMembersQueryKey(), exact: true }),
      onSuccess: showChanged,
      // Every outcome, a lost answer included, is settled by the server's list.
      onSettled: () => void client.invalidateQueries({ queryKey: getListMembersQueryKey() }),
    },
  };
  const deactivate = useDeactivateMember(writeOptions);
  const reactivate = useReactivateMember(writeOptions);
  const deactivating = asked?.action === "deactivate" ? asked.member : undefined;
  const reactivating = asked?.action === "reactivate" ? asked.member : undefined;
  const reactivation = reactivationWords(underMaintenance);

  // choose opens the dialog that asks about action for member. The password
  // dialog resets its own write.
  function choose(action: MemberAction, member: Member): void {
    deactivate.reset();
    setAsked({ action, member });
  }

  // confirm sends the deactivation the dialog asks about, of member.
  function confirm(member: Member): void {
    if (deactivate.isPending) return;
    deactivate.mutate({ id: member.id }, { onSuccess: () => setAsked(undefined) });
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
            onChoose={(action) => choose(action, member)}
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
      <ConfirmDialog
        question={
          deactivating && {
            title: (
              <>
                {actionWords.deactivate.action} <Address email={deactivating.email} after="?" />
              </>
            ),
            description: actionWords.deactivate.consequence,
            action: actionWords.deactivate.confirm,
            working: actionWords.deactivate.working,
            tone: "destructive",
            failure: writeFailure(deactivate.error, (err) =>
              failureOf(err, "deactivate", deactivating),
            ),
            onConfirm: () => confirm(deactivating),
          }
        }
        pending={deactivate.isPending}
        onClose={() => setAsked(undefined)}
      />
      <PasswordDialog
        question={
          reactivating && {
            title: (
              <>
                {actionWords.reactivate.action} <Address email={reactivating.email} after="?" />
              </>
            ),
            label: `${actionWords.reactivate.action} ${reactivating.email}?`,
            text: reactivation.consequence,
            reason: reactivation.reason,
            button: actionWords.reactivate.confirm,
            working: actionWords.reactivate.working,
            message: (err) => failureOf(err, "reactivate", reactivating),
            variables: (currentPassword) => ({ id: reactivating.id, data: { currentPassword } }),
            onDone: () => setAsked(undefined),
          }
        }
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
