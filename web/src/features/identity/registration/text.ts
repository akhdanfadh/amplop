import type { ProblemType } from "@/api/generated/model";
import { failureMessage, userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import type { EarlierTries, Ended } from "@/features/identity/password-from-link/end";
import { registrationClosed } from "./closed";

const notFound = 404;
const conflict = 409;
const badGateway = 502;
const emailNotSentType: ProblemType = "/api/v0/problems/email-not-sent";
const linkInvalidType: ProblemType = "/api/v0/problems/registration-link-invalid";
const accountExistsType: ProblemType = "/api/v0/problems/registration-account-exists";

/**
 * The page's name, in the settings sidebar and as its title.
 */
export const registrationName = "Registration";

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
          "An earlier try probably created your account. Sign in with the password you sent then. If that doesn't work, reset your password from the sign-in page.",
        links: ["sign-in"],
      };
    return {
      title: "You already have an account",
      message: userMessage(err),
      links: ["sign-in"],
    };
  }
  // A close or an expiry is refused before the account is looked at, so
  // after a try whose answer was lost the account may exist all the same:
  // signing in comes first, and what to do when that fails after it.
  if (registrationClosed(err))
    return {
      title: "Registration is closed",
      // Closing deletes every link, and so does the restore that puts amplop
      // under maintenance, so this one can't work again.
      message:
        earlier === "unknown"
          ? "This link no longer works, but an earlier try might have created your account: sign in with the password you sent then. If that doesn't work, ask an administrator."
          : `${userMessage(err)} You'll need a new link once registration is open again.`,
      links: ["sign-in"],
    };
  if (err.status === notFound && type === linkInvalidType) {
    const title = "This link no longer works";
    if (earlier === "unknown")
      return {
        title,
        message:
          "An earlier try might have created your account: sign in with the password you sent then. If that doesn't work, ask for a new link.",
        links: ["sign-in", "new-link"],
      };
    return { title, message: userMessage(err), links: ["new-link", "sign-in"] };
  }
  return undefined;
}
