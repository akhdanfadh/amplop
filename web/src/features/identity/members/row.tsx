import type { ReactElement } from "react";
import {
  BanIcon,
  CircleDashedIcon,
  ShieldCheckIcon,
  ShieldUserIcon,
  UserRoundIcon,
} from "lucide-react";
import type { Member } from "@/api/generated/model";
import { Address } from "@/components/address";
import { SettingsRow } from "@/components/settings-list";
import { StatusBadge, StatusWord } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { When } from "@/components/when";
import { actionWords, type MemberAction } from "./text";

/**
 * MemberRow is a member's row in the list: their address and, as badges, only
 * what differs from an ordinary member, then two-factor and the joined date,
 * and a button for the action the server offers, if any. you marks the
 * signed-in account; onChoose asks to confirm action.
 */
export function MemberRow({
  member,
  you,
  onChoose,
}: {
  member: Member;
  you: boolean;
  onChoose: (action: MemberAction) => void;
}): ReactElement {
  const action = offeredAction(member);
  const addressId = `member-${member.id}`;
  return (
    <SettingsRow
      actions={
        action && (
          <Button
            type="button"
            // The two actions are opposites in one list, and their words look
            // alike. The red one opens a dialog whose button is the same red.
            variant={action === "deactivate" ? "destructive" : "outline"}
            aria-describedby={addressId}
            onPress={() => onChoose(action)}
          >
            {actionWords[action].action}
          </Button>
        )
      }
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        {/* An address can hold one character wider than its line, which no
            browser breaks, e.g. Korean consonants in a row. It is cut here, or
            it would run under the button. */}
        <p id={addressId} className="overflow-hidden font-medium">
          <Address email={member.email} />
        </p>
        {you && (
          <StatusBadge tone="neutral" icon={UserRoundIcon}>
            You
          </StatusBadge>
        )}
        {member.role === "admin" && (
          <StatusBadge tone="neutral" icon={ShieldUserIcon}>
            Admin
          </StatusBadge>
        )}
        {member.deactivatedAt !== null && (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <StatusBadge tone="neutral" icon={BanIcon}>
              Deactivated
            </StatusBadge>
            <span className="text-muted-foreground">
              <When iso={member.deactivatedAt} show="day" />
            </span>
          </span>
        )}
        {!member.emailVerified && (
          <StatusBadge tone="neutral" icon={CircleDashedIcon}>
            Not verified
          </StatusBadge>
        )}
      </div>
      <p className="flex flex-wrap gap-x-3 text-muted-foreground">
        {/* Neither answer is the usual one, so both are said. The words look
            alike, so on has an icon and a colour. */}
        {member.totpEnabled ? (
          <StatusWord tone="success" icon={ShieldCheckIcon}>
            Two-factor on
          </StatusWord>
        ) : (
          <span>Two-factor off</span>
        )}
        <span>
          Joined <When iso={member.joinedAt} show="day" />
        </span>
      </p>
    </SettingsRow>
  );
}

/**
 * offeredAction returns the action member's row offers: the one that
 * changes its status, when the server allows it, else none.
 */
function offeredAction(member: Member): MemberAction | undefined {
  const next: MemberAction = member.deactivatedAt === null ? "deactivate" : "reactivate";
  return member.allowedActions.includes(next) ? next : undefined;
}
