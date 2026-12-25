import type { ProblemType } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";

const notFound = 404;
const conflict = 409;
const badGateway = 502;
const alreadyVerifiedType: ProblemType = "/api/v0/problems/email-already-verified";
const emailNotSentType: ProblemType = "/api/v0/problems/email-not-sent";
const linkInvalidType: ProblemType = "/api/v0/problems/email-verification-link-invalid";

/**
 * sentMessage tells the user where a verification link went.
 */
export function sentMessage(address: string): string {
  return `Check your inbox at ${address}. The link expires in 24 hours.`;
}

/**
 * alreadyVerified reports whether a send failed because the address is
 * already verified.
 */
export function alreadyVerified(err: ApiError): boolean {
  return err.status === conflict && err.problem?.type === alreadyVerifiedType;
}

/**
 * sendErrorMessage words a failed request for a verification link.
 */
export function sendErrorMessage(err: ApiError): string {
  // Go saves a link before sending it, so even a failed send may deliver one,
  // and every unexpired link works. That failure's own text says when to try
  // again. The second advice asks for another try, which is safe: the limit
  // bounds how many are sent.
  const advice =
    err.status === badGateway && err.problem?.type === emailNotSentType
      ? "If an email still arrives, its link works."
      : "The link might not have been sent. If no email arrives in a few minutes, send another.";
  return failureMessage(err, advice);
}

/**
 * linkInvalid reports whether the API refused a link as expired or unknown.
 */
export function linkInvalid(err: ApiError): boolean {
  return err.status === notFound && err.problem?.type === linkInvalidType;
}

/**
 * redeemErrorMessage words a failed redeem. verified is whether the
 * signed-in account's address is verified, false when signed out.
 */
export function redeemErrorMessage(err: ApiError, verified: boolean): string {
  // A link that expired after it verified the account reads "not valid" on a
  // later visit.
  if (linkInvalid(err) && verified)
    return "This link is no longer valid, but your email address is already verified.";
  return failureMessage(err, "Your email address might not have been verified. Try again.");
}

// Security's email section: its heading and what the address is for.

export const emailTitle = "Email address";
export const emailAbout = "You sign in with it, and amplop sends your account emails here.";
