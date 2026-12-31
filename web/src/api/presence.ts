import { useSyncExternalStore } from "react";
import type { QueryClient } from "@tanstack/react-query";
import type { AnyRouter } from "@tanstack/react-router";
import { Store } from "@tanstack/react-store";
import { clearAccountData } from "./account-data";

/**
 * What a tab knows of its pages' member: "here"; "asking", another tab
 * changed the session and the server has not said yet whose it is;
 * "unreached", it was asked and gave no answer, so it is asked again;
 * "gone", the session is another member's, the member signed out there, the
 * answer did not say whose it is, or a sign-in or a password reset in this tab
 * was answered under the page (watchOtherTabs); "signed-out", the member signed
 * out in this tab, and sign-in is opening; "session-ended", the session ended
 * by itself, and sign-in is opening.
 */
export type Presence = "here" | "asking" | "unreached" | "gone" | "signed-out" | "session-ended";

/**
 * What this tab knows now. The root draws from it (usePresence).
 */
export const presence = new Store<Presence>("here");

/**
 * openSignIn ends the page once its member's session has: it has the root take
 * every page off the screen, clears what the tab holds for them, tells the
 * browser's other tabs, and opens sign-in. why says how the session ended:
 * "signed-out", its member signed out in this tab, opens plain sign-in;
 * "session-ended", it ended by itself, opens one that says so and returns to
 * the page afterwards. It returns once a page shows again, or at once in a tab
 * that is gone already.
 *
 * DESIGN: the page goes with the data, as in startOver. Sign-in can take a
 * moment to open, and a page still there would draw without its data, offer
 * Sign out again for a member it no longer knows, or show backup codes whose
 * question has closed.
 */
export async function openSignIn(
  client: QueryClient,
  router: AnyRouter,
  why: "signed-out" | "session-ended",
): Promise<void> {
  // Gone is final: another tab signed out first, and the start page is opening.
  if (presence.get() === "gone") return;
  // Past the page's leave warning: the session is gone, and the page with it.
  const plain = { to: "/sign-in", replace: true, ignoreBlocker: true };
  // A Sign out wins, and is cleared and told once. Back, while its sign-in opens,
  // runs the guard of a page that needs a session, whose 401 ends the session
  // once more: a way back would lead whoever signs in next to that page.
  if (signedOutHere()) {
    await router.navigate(plain);
    return;
  }
  // 1. Take the page off the screen and clear its data in one go: React draws
  // only after both, so no page draws without its member.
  presence.setState(() => why);
  clearAccountData(client, why === "signed-out" ? "signed-out" : "changed");
  // 2. Open sign-in. The tab still says why, which sign-in's guard reads
  // (signedOutHere).
  await router.navigate(
    why === "signed-out"
      ? plain
      : {
          ...plain,
          search: { redirect: router.latestLocation.href },
          state: { sessionEnded: true },
        },
  );
  // 3. Draw pages again only now that sign-in, or the error of a page that
  // failed to load, takes the old page's place. Not in a tab that is gone
  // since, by another tab's sign-out.
  if (presence.get() === why) presence.setState(() => "here");
}

/**
 * signedOutHere reports whether the member has just signed out in this tab and
 * sign-in is opening, e.g. for its guard, which then knows that nobody is
 * signed in.
 */
export function signedOutHere(): boolean {
  return presence.get() === "signed-out";
}

/**
 * pagesGone reports whether the root has taken every page off the screen for
 * good, given what the tab knows, or what it knows now when left out. A covered
 * page ("asking", "unreached") is still there.
 */
export function pagesGone(known = presence.get()): boolean {
  return known === "gone" || known === "signed-out" || known === "session-ended";
}

/**
 * usePresence returns what the tab knows of its pages' member, for the
 * root, which covers the page until it knows and drops it once they are gone
 * or sign-in is opening.
 *
 * DESIGN: React's own hook, not the store's useSelector, which gives React the
 * store's value now as the shell's too (from its source, not documented). News
 * from another tab that comes before the first render would then fail that
 * render, since the browser must draw first what the shell holds (React's
 * useSyncExternalStore).
 */
export function usePresence(): Presence {
  return useSyncExternalStore(
    (tell) => presence.subscribe(tell).unsubscribe,
    () => presence.get(),
    // What the build draws the shell for, in Node.
    () => "here",
  );
}
