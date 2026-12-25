import type { ReactElement, ReactNode } from "react";
import { RequestReference } from "@/components/request-reference";
import { FieldError } from "@/components/ui/field";
import { cn } from "@/lib/cn";

/**
 * RequestError shows why a form's request failed: errors as an alert, then
 * children, e.g. a button to check the outcome, then the request reference
 * when there are errors and requestId is given. The failure scrolls into
 * the window as it appears, unless a field of its form was refused too. It
 * renders nothing when it has neither errors nor children.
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
  if (errors.length === 0 && !children) return null;

  return (
    <div className={cn("flex scroll-room flex-col gap-2", className)}>
      {/* Unlike a field's error, which is read with its field, nothing
          points at this one, so it is announced as it appears. */}
      <FieldError ref={showFailure} role="alert" errors={errors} />
      {children}
      {/* No errors means the fields show the whole refusal; a reference is
          for reporting a fault, which a refused value is not. */}
      {errors.length > 0 && <RequestReference id={requestId} />}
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
