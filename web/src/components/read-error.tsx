import type { ReactElement } from "react";
import type { ReadFailure } from "@/api/read-failure";
import type { ApiError } from "@/api/transport";
import { cn } from "@/lib/cn";
import { RequestReference } from "@/components/request-reference";
import { RetryButton } from "@/components/retry-button";

/**
 * ReadError says that a read the page needs failed: message, the request
 * reference when the API answered, and Try again. failure is that read's,
 * from useReadFailure, or two reads' from joinFailures. placement says where
 * it shows: "in-page", the default, as an alert, which a screen reader reads
 * at once; or as the "whole-page" state, whose focused heading already
 * announces it. isDisabled holds Try again, e.g. while a write of the page
 * runs.
 */
export function ReadError({
  message,
  failure,
  placement = "in-page",
  isDisabled,
}: {
  message: string;
  failure: ReadFailure<ApiError>;
  placement?: "in-page" | "whole-page";
  isDisabled?: boolean;
}): ReactElement {
  return (
    <div
      // Where a whole-page state is a card (StatePage), spaced as the card is.
      className={cn(
        "flex flex-col gap-3",
        placement === "whole-page" && "in-data-[slot=card]:gap-6",
      )}
      role={placement === "in-page" ? "alert" : undefined}
    >
      <p>{message}</p>
      <RequestReference id={failure.error?.requestId} />
      <RetryButton
        ownLine
        // And as wide as the card there.
        className={
          placement === "whole-page" ? "in-data-[slot=card]:justify-items-stretch" : undefined
        }
        isDisabled={isDisabled}
        retrying={failure.retrying}
        onRetry={failure.retry}
      />
    </div>
  );
}
