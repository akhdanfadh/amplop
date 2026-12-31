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
import { MemberRow } from "./row";
import { actionConsequence, actionWords, type MemberAction } from "./text";

/**
 * MemberList lists every account and deactivates or reactivates members,
 * each change confirmed and held in a dialog until the server answers.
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
  const write = asked?.action === "reactivate" ? reactivate : deactivate;
  const words = asked && actionWords[asked.action];

  // choose opens the dialog that confirms action for member.
  function choose(action: MemberAction, member: Member): void {
    deactivate.reset();
    reactivate.reset();
    setAsked({ action, member });
  }

  // confirm sends the change the dialog asks about, to member.
  function confirm(member: Member): void {
    if (write.isPending) return;
    write.mutate({ id: member.id }, { onSuccess: () => setAsked(undefined) });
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
          asked &&
          words && {
            title: (
              <>
                {words.action} <Address email={asked.member.email} after="?" />
              </>
            ),
            description: actionConsequence(asked.action, underMaintenance),
            action: words.confirm,
            working: words.working,
            tone: asked.action === "deactivate" ? "destructive" : "default",
            failure: writeFailure(write.error, (err) =>
              failureMessage(
                err,
                // Repeating an action changes nothing the second time.
                `${asked.member.email} might not have been ${words.done}. Try again.`,
                `Couldn't ${words.verb} ${asked.member.email}.`,
              ),
            ),
            onConfirm: () => confirm(asked.member),
          }
        }
        pending={write.isPending}
        onClose={() => setAsked(undefined)}
      />
    </>
  );
}
