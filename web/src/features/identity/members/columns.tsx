import type { ReactElement } from "react";
import { BanIcon, CircleDashedIcon, ShieldUserIcon, UserRoundIcon } from "lucide-react";
import { createColumnHelper, metaHelper, tableFeatures } from "@tanstack/react-table";
import type { Member } from "@/api/generated/model";
import { Address } from "@/components/address";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { actionWords, formatDate, offeredAction, type MemberAction } from "./text";

/**
 * MemberTableMeta is what the cells read from the table that renders them.
 */
type MemberTableMeta = {
  yourEmail: string;
  /**
   * Asks to confirm action for member.
   */
  onChoose: (action: MemberAction, member: Member) => void;
};

/**
 * The first column stays at the left while the rest scroll sideways under
 * it; a hairline marks its edge only while they do (data-scrolled on the
 * scroll box, the group "table"). Its background follows the row's hover,
 * or scrolled cells would show through.
 */
const pinnedClass =
  "sticky left-0 bg-background group-hover/row:bg-muted group-data-scrolled/table:shadow-[inset_-1px_0_0_var(--color-border)]";

/**
 * features are the table features the member list uses, with its meta types.
 */
export const features = tableFeatures({
  tableMeta: metaHelper<MemberTableMeta>(),
  columnMeta: metaHelper<{ headClassName?: string; cellClassName?: string; rowHeader?: true }>(),
});
const column = createColumnHelper<typeof features, Member>();

/**
 * columns are the member list's columns, in display order: who, then the
 * status the page's action changes, then the rest, then the action.
 */
export const columns = column.columns([
  column.accessor("email", {
    header: "Member",
    meta: {
      rowHeader: true,
      // The header is pinned both ways; its edge shows on both sides while
      // the columns scroll under it.
      headClassName:
        "left-0 z-30 group-data-scrolled/table:shadow-[inset_-1px_-1px_0_var(--color-border)]",
      // An address can hold one character wider than the column, which no
      // browser breaks, e.g. Korean consonants in a row. It is cut here, or
      // it would lie over the row's button and take its presses; and below
      // @md it cannot widen the column, or that would lie over every row's.
      cellClassName: `${pinnedClass} z-10 max-w-36 min-w-36 overflow-hidden whitespace-normal @md:max-w-64 @md:min-w-48`,
    },
    cell: ({ row, table }) => (
      <MemberCell
        member={row.original}
        you={row.original.email === table.options.meta?.yourEmail}
      />
    ),
  }),
  column.accessor("deactivatedAt", {
    id: "status",
    header: "Status",
    cell: ({ getValue }) => <StatusCell deactivatedAt={getValue()} />,
  }),
  column.accessor("totpEnabled", {
    header: "Two-factor",
    cell: ({ getValue }) => (getValue() ? "On" : "Off"),
  }),
  column.accessor("joinedAt", {
    header: "Joined",
    meta: { cellClassName: "tabular-nums" },
    cell: ({ getValue }) => <DateCell iso={getValue()} />,
  }),
  column.display({
    id: "action",
    header: () => <span className="sr-only">Actions</span>,
    meta: { cellClassName: "text-right" },
    cell: ({ row, table }) => {
      const meta = table.options.meta;
      return meta ? <ActionCell member={row.original} onChoose={meta.onChoose} /> : null;
    },
  }),
]);

/**
 * MemberCell shows an account's address and, as badges, only what differs
 * from an ordinary member: you, an administrator, an unverified address.
 */
function MemberCell({ member, you }: { member: Member; you: boolean }): ReactElement {
  const admin = member.role === "admin";
  return (
    <span className="flex flex-col items-start gap-1">
      <Address email={member.email} />
      {(you || admin || !member.emailVerified) && (
        <span className="flex flex-wrap gap-1">
          {you && (
            <StatusBadge tone="neutral" icon={UserRoundIcon}>
              You
            </StatusBadge>
          )}
          {admin && (
            <StatusBadge tone="neutral" icon={ShieldUserIcon}>
              Admin
            </StatusBadge>
          )}
          {!member.emailVerified && (
            <StatusBadge tone="neutral" icon={CircleDashedIcon}>
              Not verified
            </StatusBadge>
          )}
        </span>
      )}
    </span>
  );
}

/**
 * StatusCell shows Active quietly, as most rows are, and a deactivated
 * account as a badge with its date.
 */
function StatusCell({ deactivatedAt }: { deactivatedAt: string | null }): ReactElement {
  if (deactivatedAt === null) return <span className="text-muted-foreground">Active</span>;
  return (
    <span className="flex flex-col items-start gap-1">
      <StatusBadge tone="neutral" icon={BanIcon}>
        Deactivated
      </StatusBadge>
      <DateCell iso={deactivatedAt} className="text-xs text-muted-foreground tabular-nums" />
    </span>
  );
}

/**
 * DateCell shows the calendar date of iso.
 */
function DateCell({ iso, className }: { iso: string; className?: string }): ReactElement {
  return (
    <time dateTime={iso} className={className}>
      {formatDate(iso)}
    </time>
  );
}

/**
 * ActionCell is the button for the action member's row offers, or nothing.
 */
function ActionCell({
  member,
  onChoose,
}: {
  member: Member;
  onChoose: (action: MemberAction, member: Member) => void;
}): ReactElement | null {
  const action = offeredAction(member);
  if (!action) return null;
  return (
    <Button type="button" variant="outline" onPress={() => onChoose(action, member)}>
      {actionWords(action).action}
    </Button>
  );
}
