import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";

/**
 * endErrorMessage words a failed request to end maintenance. Ending it again
 * changes nothing, so a lost answer asks only to try again.
 */
export function endErrorMessage(err: ApiError): string {
  return failureMessage(
    err,
    "Maintenance might not have ended. Try again.",
    "Couldn't end maintenance.",
  );
}
