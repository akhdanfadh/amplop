import { getCurrentSession } from "@/api/generated/amplop";
import { isSessionEnded } from "@/api/session";

/**
 * What a look at the session found: "signed-in", "signed-out", or "unknown",
 * when amplop did not say.
 */
export type LookedUp = "signed-in" | "signed-out" | "unknown";

/**
 * lookUpSession reads once whether this browser is signed in, after a sign-in
 * or a Sign out whose answer was lost. It never rejects.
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
