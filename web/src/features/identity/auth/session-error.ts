import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";

const unauthorized = 401;
const forbidden = 403;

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
 * attempt, so that only starting again can continue: a 401 or a 403.
 */
export function challengeEnded(err: ApiError): boolean {
  // A 401 is an expired or used challenge. A 403 is mostly an account
  // deactivated after its password was accepted, but a refused request
  // source is one too; starting again is the way on from either.
  return err.status === unauthorized || err.status === forbidden;
}
