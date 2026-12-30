import { failureMessage, faultReference, uncertainOutcome, userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import type { ChoiceText } from "@/components/choice-dialog";
import type { LookedUp } from "./look-up";

/**
 * What the password step and the code step advise when a sign-in's outcome is
 * unknown.
 */
export const signInUncertain = "Signing in might not have worked. Try again.";

/**
 * Why a Sign out did not sign the member out, or might not have: title says
 * whether they are still signed in, description why and what to do, and
 * requestId is the code to report a fault with.
 */
export type SignOutFailure = { title: string; description: string; requestId?: string };

const stillSignedIn = "You're still signed in";
const mightBeSignedIn = "You might still be signed in";

/**
 * signOutFailure words a Sign out that failed with err. found is what the look
 * at the session found after a lost answer, undefined when amplop refused, and
 * online whether the browser has a connection.
 */
export function signOutFailure(
  err: ApiError,
  found: Exclude<LookedUp, "signed-out"> | undefined,
  online: boolean,
): SignOutFailure {
  if (found === undefined) return { title: stillSignedIn, description: userMessage(err) };

  const requestId = faultReference(err);
  if (found === "signed-in")
    return {
      title: stillSignedIn,
      description:
        "amplop couldn't sign you out. On a shared computer, try again before you leave.",
      requestId,
    };
  if (!online)
    return {
      title: mightBeSignedIn,
      description: "You're offline. On a shared computer, sign out before you leave.",
      requestId,
    };
  const advice = "On a shared computer, try again before you leave.";
  return {
    title: mightBeSignedIn,
    // A refusal that gets here is not amplop's own, e.g. a proxy's, so its
    // cause tells the member nothing.
    description: uncertainOutcome(err) ? failureMessage(err, advice) : advice,
    requestId,
  };
}

/**
 * stillChanging is what a Sign out asks that has waited a while for the
 * member's mail changes, with the seconds left to answer.
 */
export function stillChanging(seconds: number): ChoiceText {
  return {
    title: "Sign out before your mail changes are done?",
    description: `amplop is still working on them. Signing out now leaves the rest of that mail as it was. If you don't choose, you'll be signed out in ${seconds === 1 ? "1 second" : `${seconds} seconds`}.`,
    stay: "Stay signed in",
    leave: "Sign out now",
    leaveVariant: "default",
  };
}
