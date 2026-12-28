import type { ProblemType } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import type { EarlierTries, Ended } from "@/features/identity/password-from-link/end";

const notFound = 404;
const conflict = 409;
const badGateway = 502;
const closedType: ProblemType = "/api/v0/problems/registration-closed";
const emailNotSentType: ProblemType = "/api/v0/problems/email-not-sent";
const linkInvalidType: ProblemType = "/api/v0/problems/registration-link-invalid";
const accountExistsType: ProblemType = "/api/v0/problems/registration-account-exists";

/**
 * requested answers every accepted request for a sign-up link: a lead under
 * "Check your email" and the address, and what to expect. The API answers
 * the same whether the address has an account, got a notice, or got nothing
 * because it asked too often, so limit tells everyone about that last case.
 */
export const requested = {
  lead: "Look for a message at this address.",
  body: "A sign-up link expires in 24 hours. If nothing arrives in a few minutes, check your spam folder.",
  limit:
    "amplop sends only a few messages a day to one address. If you've asked several times today, try again tomorrow or ask an administrator.",
};

/**
 * registrationClosed reports whether err refused a request because
 * registration is not open, which includes paused, or a completion because
 * it is closed.
 */
export function registrationClosed(err: ApiError): boolean {
  return err.status === conflict && err.problem?.type === closedType;
}

/**
 * requestErrorMessage words a failed request for a sign-up link.
 */
export function requestErrorMessage(err: ApiError): string {
  // Go saves, sends, and limits these links as it does verification links, so
  // sendErrorMessage (email-verification/text.ts) says why each advice fits.
  const advice =
    err.status === badGateway && err.problem?.type === emailNotSentType
      ? "If an email still arrives, its link works."
      : "The email might not have been sent. If nothing arrives in a few minutes, try again.";
  return failureMessage(err, advice);
}

/**
 * completeErrorMessage words a failed attempt to create an account from a
 * sign-up link.
 */
export function completeErrorMessage(err: ApiError): string {
  // A try after the account was created answers that it exists, so another
  // try is safe and tells.
  return failureMessage(err, "Your account might not have been created. Try again.");
}

/**
 * completeEnd returns the page's end for err, a refused completion that no
 * retry with the same link can change, after earlier tries; undefined when
 * another try may work, e.g. after an answer that was lost.
 */
export function completeEnd(err: ApiError, earlier: EarlierTries): Ended | undefined {
  const type = err.problem?.type;
  if (err.status === conflict && type === accountExistsType) {
    // After a try whose answer was lost, that try most likely made the
    // account. The fields may have been edited since, so this names that
    // try, not the last one.
    if (earlier === "unknown")
      return {
        title: "Your account was probably created",
        message:
          "An earlier try probably created your account. Sign in with the password you sent then. If you're not sure which one that was, reset your password from the sign-in page.",
        links: ["sign-in"],
      };
    return {
      title: "You already have an account",
      message: completeErrorMessage(err),
      links: ["sign-in"],
    };
  }
  // A close or an expiry is refused before the account is looked at, so
  // after a try whose answer was lost the account may exist all the same.
  const maybeCreated =
    earlier === "unknown"
      ? " An earlier try might have created your account: sign in with the password you sent then."
      : "";
  // Closing deletes every link, so this one can't work again.
  if (registrationClosed(err))
    return {
      title: "Registration is closed",
      message: `${completeErrorMessage(err)} Ask an administrator to open it again.${maybeCreated}`,
      links: ["sign-in"],
    };
  if (err.status === notFound && type === linkInvalidType)
    return {
      title: "This link no longer works",
      message: `${completeErrorMessage(err)}${maybeCreated}`,
      links: ["new-link", "sign-in"],
    };
  return undefined;
}
