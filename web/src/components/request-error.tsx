import type { ReactElement, ReactNode } from "react";
import { ErrorLine } from "@/components/error-line";
import { RequestReference } from "@/components/request-reference";
import { cn } from "@/lib/cn";

/**
 * RequestError shows why a form's request failed: errors as an alert,
 * marked with an icon as a field's error is, then children, e.g. a button
 * to check the outcome, then the request reference when requestId is
 * given. The failure scrolls into the window as it appears, unless a field
 * of its form was refused too. It renders nothing without errors.
 */
export function RequestError({
  errors,
  requestId,
  className,
  children,
}: {
  errors: readonly { message: string }[];
  requestId?: string;
  className?: string;
  children?: ReactNode;
}): ReactElement | null {
  // Nothing failed, or the fields show the whole refusal; a reference is
  // for reporting a fault, which a refused value is not.
  if (errors.length === 0) return null;

  return (
    <div className={cn("flex scroll-room flex-col gap-2", className)}>
      {/* Unlike a field's error, which is read with its field, nothing
          points at this one, so it is announced as it appears. */}
      <ErrorLine ref={showFailure} role="alert" errors={errors} />
      {children}
      <RequestReference id={requestId} />
    </div>
  );
}

/**
 * showFailure scrolls the failure around alert into the window, as far as
 * needed, when it appears, e.g. after Enter in a field far above it, where
 * focus stays. It leaves the page alone when the form around alert has a
 * refused field: the form scrolls to that field instead.
 */
function showFailure(alert: HTMLElement | null): void {
  // Not left to the order of the two scrolls: the field's error renders
  // first, and TanStack Query tells of the failure in a later task.
  if (alert?.closest("form")?.querySelector('[data-invalid="true"]')) return;
  alert?.parentElement?.scrollIntoView({ block: "nearest" });
}
