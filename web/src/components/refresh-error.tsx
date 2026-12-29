import type { ReactElement } from "react";
import { userMessage } from "@/api/problem";
import type { ReadFailure } from "@/api/read-failure";
import { isSessionEnded } from "@/api/session";
import type { ApiError } from "@/api/transport";
import { ReadError } from "@/components/read-error";

/**
 * RefreshError says above the sections of a SettingsPage that a read of what
 * they show failed, while they stay (DESIGN.md "States"): message, what
 * failed, then why, and Try again. failure is that read's. A page with two
 * reads (joinFailures) passes the error that is not an ended session, or the
 * fault beside it would go unsaid. It shows nothing without an error, nor once
 * the session has ended, which the session-end rule answers (watchSessionEnd).
 */
export function RefreshError({
  message,
  failure,
}: {
  message: string;
  failure: ReadFailure<ApiError>;
}): ReactElement | null {
  if (!failure.error || isSessionEnded(failure.error)) return null;
  return (
    <div className="py-6 text-sm">
      <ReadError message={`${message} ${userMessage(failure.error)}`} failure={failure} />
    </div>
  );
}
