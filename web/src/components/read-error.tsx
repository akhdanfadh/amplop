import type { ReactElement } from "react";
import type { ReadFailure } from "@/api/read-failure";
import type { ApiError } from "@/api/transport";
import { RequestReference } from "@/components/request-reference";
import { RetryButton } from "@/components/retry-button";

/**
 * ReadError says that a read the page needs failed: message, the request
 * reference when the API answered, and Try again. failure is that read's,
 * from useReadFailure. placement says where it shows: "in-page", the
 * default, as an alert, which a screen reader reads at once; or as the
 * "whole-page" state, whose focused heading already announces it.
 */
export function ReadError({
  message,
  failure,
  placement = "in-page",
}: {
  message: string;
  failure: ReadFailure<ApiError>;
  placement?: "in-page" | "whole-page";
}): ReactElement {
  return (
    <div className="flex flex-col gap-3" role={placement === "in-page" ? "alert" : undefined}>
      <p>{message}</p>
      <RequestReference id={failure.error?.requestId} />
      <RetryButton
        className="w-fit whitespace-normal"
        retrying={failure.retrying}
        onRetry={failure.retry}
      />
    </div>
  );
}
