import { failureMessage } from "@/api/problem";
import type { CurrentSession } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";

/**
 * Why amplop is under maintenance, as the session says it.
 */
export type MaintenanceReason = NonNullable<CurrentSession["maintenanceReason"]>;

/**
 * The name of the page that switches maintenance.
 */
export const maintenanceName = "Maintenance";

/**
 * endQuestion returns what the dialog that ends a maintenance started for reason
 * asks.
 */
export function endQuestion(reason: MaintenanceReason) {
  const who = {
    restore:
      "Everyone who is active in Members can sign in again. That includes anyone deactivated after the backup was made, unless you deactivated them again.",
    "by-hand": "Everyone can use amplop again.",
  }[reason];
  return {
    title: "End maintenance?",
    label: "End maintenance?",
    text: `${who} Visitors can create member accounts if registration is open.`,
    reason: "this lets members back in",
    button: "End maintenance",
    working: "Ending...",
    message: endErrorMessage,
  };
}

/**
 * startErrorMessage words a failed request to start maintenance. Starting it
 * again changes nothing, so a lost answer asks only to try again.
 */
export function startErrorMessage(err: ApiError): string {
  return failureMessage(
    err,
    "Maintenance might not have started. Try again.",
    "Couldn't start maintenance.",
  );
}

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
