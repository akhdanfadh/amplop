import type { ProblemType } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";

const forbidden = 403;
const challengeInvalidType: ProblemType = "/api/v0/problems/sign-in-challenge-invalid";

const unknownOutcome = "Signing in might not have worked. Try again.";

/**
 * sessionMessage words a failed sign-in, with what to do when its outcome is
 * unknown.
 */
export function sessionMessage(err: ApiError): string {
  return failureMessage(err, unknownOutcome);
}

/**
 * challengeEnded reports whether err from the code step ends the sign-in
 * attempt, so that only starting again can continue: the challenge is no
 * longer valid, or a 403.
 */
export function challengeEnded(err: ApiError): boolean {
  // The type is an expired or used challenge, and needs no status beside it:
  // only this step's 401 has it. A 403 is mostly an account deactivated after
  // its password was accepted, but a refused request source is one too;
  // starting again is the way on from any of them.
  return err.problem?.type === challengeInvalidType || err.status === forbidden;
}
