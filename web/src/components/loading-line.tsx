import type { ReactElement } from "react";
import { Spinner } from "@/components/ui/spinner";
import { cn } from "@/lib/cn";

/**
 * LoadingLine says that something whose shape is not known yet is on its way,
 * children naming it, e.g. "Loading message...", beside a spinner. It shows
 * after a moment (pending-delay), so a quick load shows nothing, and holds its
 * room from the start; with isNews, children also tell something new, and it
 * shows at once. What has a known shape shows a Skeleton instead
 * (DESIGN.md "States").
 */
export function LoadingLine({
  isNews = false,
  children,
}: {
  isNews?: boolean;
  children: string;
}): ReactElement {
  return (
    <output
      className={cn("flex items-center gap-2 text-muted-foreground", !isNews && "pending-delay")}
    >
      <Spinner />
      {children}
    </output>
  );
}
