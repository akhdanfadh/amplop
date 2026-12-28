import { getCurrentSession } from "@/api/generated/amplop";
import { isSessionEnded } from "@/api/session";

/**
 * What a look at the session found: "signed-in", "signed-out", or "unknown",
 * when amplop did not say.
 */
export type LookedUp = "signed-in" | "signed-out" | "unknown";

/**
 * lookUpSession reads once whether this browser is signed in, after a Sign out
 * whose answer was lost. It never rejects.
 */
export async function lookUpSession(): Promise<LookedUp> {
  try {
    // Not through the cache: a read already on its way may have left before
    // the session changed, and this one would join it.
    await getCurrentSession();
    return "signed-in";
  } catch (err) {
    return isSessionEnded(err) ? "signed-out" : "unknown";
  }
}

/**
 * signedInAs reads once whether this browser is signed in to the account that
 * address, as typed, signs in to, after a sign-in whose answer was lost. It
 * says no for another account's session, e.g. the one that sign-in would have
 * replaced, and for a read that failed. It never rejects.
 */
export async function signedInAs(address: string): Promise<boolean> {
  try {
    // Not through the cache, as in lookUpSession.
    const { email } = (await getCurrentSession()).data;
    return lowerAtoZ(email) === lowerAtoZ(address);
  } catch {
    return false;
  }
}

/**
 * lowerAtoZ returns text with A to Z in lower case and every other letter as it
 * is, since the server matches only those in either case (Sign In's email in
 * the API contract): "É" and "é" are two accounts.
 */
function lowerAtoZ(text: string): string {
  return Array.from(text, (letter) =>
    letter >= "A" && letter <= "Z" ? letter.toLowerCase() : letter,
  ).join("");
}
