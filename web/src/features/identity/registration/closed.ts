import type { ProblemType } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";

const conflict = 409;
const closedType: ProblemType = "/api/v0/problems/registration-closed";

/**
 * registrationClosed reports whether err refused a request because
 * registration is not open, which includes paused, or a completion because
 * it is closed. During maintenance a request is refused so too, whatever an
 * administrator chose.
 */
export function registrationClosed(err: ApiError): boolean {
  return err.status === conflict && err.problem?.type === closedType;
}
