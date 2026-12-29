import type { ReactElement } from "react";
import { Spinner } from "@/components/ui/spinner";

/**
 * LoadingLine says that something whose shape is not known yet is on its way,
 * children naming it, e.g. "Loading message...", beside a spinner. It shows
 * after a moment (pending-delay), so a quick load shows nothing, and holds its
 * room from the start. What has a known shape shows a Skeleton instead
 * (DESIGN.md "States").
 */
export function LoadingLine({ children }: { children: string }): ReactElement {
  return (
    <output className="flex pending-delay items-center gap-2 text-muted-foreground">
      <Spinner />
      {children}
    </output>
  );
}
