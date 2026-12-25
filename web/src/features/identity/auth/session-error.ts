import type { ProblemType } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";

const forbidden = 403;
const challengeInvalidType: ProblemType = "/api/v0/problems/sign-in-challenge-invalid";

const unknownOutcomes = {
  "sign-in": "Signing in might not have worked. Check if you're signed in before trying again.",
  "sign-out": "You might still be signed in. Try again.",
};

/**
 * sessionMessage words a failed sign-in or sign-out, with what to do when its
 * outcome is unknown.
 */
export function sessionMessage(err: ApiError, action: "sign-in" | "sign-out"): string {
  return failureMessage(err, unknownOutcomes[action]);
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
