import type { ReactElement, ReactNode } from "react";
import { noticeLooks, type NoticeTone } from "@/components/notice-box";
import { cn } from "@/lib/cn";

/**
 * ResultLine answers in place what the member just pressed, e.g. "Settings
 * saved.": children, text or nothing, after tone's icon and in its colour,
 * the form an ErrorLine gives a failure there. It is always in the page, so a
 * screen reader announces what comes into it; empty, it takes no room, not
 * even the gap to what stands above it.
 */
export function ResultLine({
  tone = "success",
  className,
  children,
}: {
  tone?: NoticeTone;
  className?: string;
  children?: ReactNode;
}): ReactElement {
  const { icon: Icon, text } = noticeLooks[tone];
  return (
    // Out of sight while empty, not `hidden`, which would take it from a
    // screen reader too.
    <output aria-atomic="true" className={cn("empty:sr-only", className)}>
      {children && (
        <span className={cn("flex items-start gap-1.5 text-sm", text)}>
          {/* On the first line's centre, however many lines the text takes. */}
          <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
          <span className="min-w-0">{children}</span>
        </span>
      )}
    </output>
  );
}
