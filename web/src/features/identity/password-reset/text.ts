import type { ProblemType } from "@/api/generated/model";
import { problemExplanation } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import type { EarlierTries, Ended } from "@/features/identity/password-from-link/end";

const notFound = 404;
const linkInvalidType: ProblemType = "/api/v0/problems/password-reset-link-invalid";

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
