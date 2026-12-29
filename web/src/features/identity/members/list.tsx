import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { faultReference } from "@/api/problem";
import {
  getListMembersQueryKey,
  useDeactivateMember,
  useReactivateMember,
} from "@/api/generated/amplop";
import type { Member, ResponseChangedMember, ResponseListedMembers } from "@/api/generated/model";
import { ConfirmDialog, type Failure } from "@/components/confirm-dialog";
import { Address } from "@/components/address";
import { textLinkClass } from "@/components/link-style";
import { SettingsList } from "@/components/settings-list";
import { MemberRow } from "./row";
import { actionWords, changeErrorMessage, type MemberAction } from "./text";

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
  // The change the dialog asks about, kept while it closes so its words stay.
  const [asked, setAsked] = useState<{ action: MemberAction; member: Member }>();
  const [open, setOpen] = useState(false);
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
  const failure: Failure | undefined =
    asked && write.error
      ? {
          message: changeErrorMessage(write.error, asked.action, asked.member.email),
          requestId: faultReference(write.error),
        }
      : undefined;
  const words = asked ? actionWords(asked.action) : actionWords("deactivate");

  // choose opens the dialog that confirms action for member.
  function choose(action: MemberAction, member: Member): void {
    deactivate.reset();
    reactivate.reset();
    setAsked({ action, member });
    setOpen(true);
  }

  // confirm sends the change the dialog asks about.
  function confirm(): void {
    if (!asked || write.isPending) return;
    write.mutate({ id: asked.member.id }, { onSuccess: () => setOpen(false) });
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
        isOpen={open}
        onOpenChange={setOpen}
        title={
          asked && (
            <>
              {words.action} <Address email={asked.member.email} after="?" />
            </>
          )
        }
        description={words.consequence}
        action={words.confirm}
        working={words.working}
        tone={asked?.action === "deactivate" ? "destructive" : "default"}
        pending={write.isPending}
        failure={failure}
        onConfirm={confirm}
      />
    </>
  );
}
