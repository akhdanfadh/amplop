import type { ReactElement, ReactNode } from "react";
import { CircleAlertIcon, CircleCheckIcon, InfoIcon } from "lucide-react";
import { cn } from "@/lib/cn";

/**
 * NoticeTone is what a NoticeBox or a ResultLine says: a change now in effect,
 * a problem the member can fix, or, as neutral, anything else worth knowing,
 * e.g. that a setup was cancelled.
 */
export type NoticeTone = "success" | "neutral" | "problem";

/**
 * noticeLooks is each tone's look: its icon, so the tone never rests on colour
 * alone, its text's colour, and its box's tint.
 */
export const noticeLooks = {
  success: { icon: CircleCheckIcon, text: "text-success", tint: "bg-success-tint" },
  neutral: { icon: InfoIcon, text: "text-foreground", tint: "bg-muted" },
  problem: { icon: CircleAlertIcon, text: "text-destructive", tint: "bg-destructive-tint" },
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
  const { icon: Icon, text, tint } = noticeLooks[tone];
  return (
    <span className={cn("flex w-fit items-start gap-2 rounded-md px-3 py-2 text-sm", text, tint)}>
      {/* On the first line's centre, however many lines the text takes. */}
      <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <span className="min-w-0">{children}</span>
    </span>
  );
}
