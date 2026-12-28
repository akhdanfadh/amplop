import type { ProblemType } from "@/api/generated/model";
import { failureMessage, problemExplanation } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import type { EarlierTries, Ended } from "@/features/identity/password-from-link/end";

const notFound = 404;
const linkInvalidType: ProblemType = "/api/v0/problems/password-reset-link-invalid";

/**
 * requested is the answer to every accepted request for a reset link: a
 * lead under "Check your email" and the address, and what to expect.
 */
export const requested = {
  // The API answers before it looks up the address, the same for every
  // address, so this says only what happens if the address can reset, and
  // limit tells everyone that asking too often stops the links.
  lead: "If this is the verified address of an active account, a reset link is on its way.",
  body: "It can take a few minutes to arrive and expires in 1 hour. If nothing arrives, check your spam folder.",
  limit:
    "amplop sends only a few links a day to one address. If you've asked several times today, try again tomorrow or ask your administrator.",
};

/**
 * requestErrorMessage words a failed request for a reset link.
 */
export function requestErrorMessage(err: ApiError): string {
  // Asking again is safe: earlier links keep working, and the limits bound
  // how many arrive.
  return failureMessage(
    err,
    "The email might not have been sent. If nothing arrives in a few minutes, try again.",
  );
}

/**
 * completeErrorMessage words a failed attempt to set a new password from a
 * reset link.
 */
export function completeErrorMessage(err: ApiError): string {
  // A reset deletes every reset link of the account, so after one that worked
  // the next try is refused, and the page's end says so (completeEnd).
  return failureMessage(err, "Your password might not have been changed. Try again.");
}

/**
 * completeEnd returns the page's end for err, a reset refused because its link
 * no longer works, which no retry with the same link can change, after
 * earlier tries; undefined when another try may work.
 */
export function completeEnd(err: ApiError, earlier: EarlierTries): Ended | undefined {
  if (err.status !== notFound || err.problem?.type !== linkInvalidType) return undefined;

  // A reset deletes the link, so an unknown try likely worked. The fields
  // may have been edited since, so this names that try, not the last one.
  if (earlier === "unknown")
    return {
      title: "Your password was probably changed",
      message:
        "This link no longer works, so an earlier try probably changed your password. Sign in with the password you sent then. If you're not sure which one that was, ask for a new link.",
      links: ["sign-in", "new-link"],
    };
  return {
    title: "This link no longer works",
    message: problemExplanation(err) ?? "This link no longer works. Ask for a new one.",
    links: ["new-link", "sign-in"],
  };
}
