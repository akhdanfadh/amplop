import type { ReactElement, ReactNode } from "react";
import { CircleAlertIcon, CircleCheckIcon, InfoIcon } from "lucide-react";
import { cn } from "@/lib/cn";

/**
 * NoticeTone is what a NoticeBox says: a change now in effect, a problem the
 * member can fix, or, as neutral, anything else worth knowing, e.g. that a
 * setup was cancelled.
 */
export type NoticeTone = "success" | "neutral" | "problem";

/**
 * Each tone's look: its icon, so the tone never rests on colour alone, and
 * its tint.
 */
const noticeLooks = {
  success: { icon: CircleCheckIcon, box: "bg-success-tint text-success" },
  neutral: { icon: InfoIcon, box: "bg-muted text-foreground" },
  problem: {
    icon: CircleAlertIcon,
    box: "bg-destructive-tint text-destructive",
  },
} as const;

/**
 * NoticeBox shows children, a sentence or two, in tone's look: a page's
 * notice, a note in a section, e.g. that a list is full, or a result on a
 * signed-out card. children is text, a part of it marked where that helps,
 * e.g. with `<code>`: never a block or a control. It announces nothing: a
 * result goes in an `<output>`, a problem in an alert.
 */
export function NoticeBox({
  tone,
  children,
}: {
  tone: NoticeTone;
  children: ReactNode;
}): ReactElement {
  const { icon: Icon, box } = noticeLooks[tone];
  return (
    <span className={cn("flex w-fit items-start gap-2 rounded-md px-3 py-2 text-sm", box)}>
      {/* On the first line's centre, however many lines the text takes. */}
      <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <span className="min-w-0">{children}</span>
    </span>
  );
}
