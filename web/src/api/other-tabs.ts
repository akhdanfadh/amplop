import { useSyncExternalStore } from "react";
import { hashKey, type QueryClient } from "@tanstack/react-query";
import type { AnyRouter } from "@tanstack/react-router";
import { getCurrentSession, getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { ResponseCurrentSession } from "@/api/generated/model";
import {
  clearTabAccountData,
  onAccountDataClear,
  onAccountDataClearedElsewhere,
} from "./account-data";
import { retryAfterDelay } from "./retry-after";
import { isSessionEnded, rereadSession } from "./session";
import { endKeptSignedOut, needsSession, showsSignedIn } from "./session-end";
import type { ApiError } from "./transport";

/**
 * What a tab knows of its pages' member: "here"; "asking", another tab
 * changed the session and the server has not said yet whose it is;
 * "unreached", it was asked and gave no answer, so it is asked again;
 * "gone", the session is another member's, the member signed out there, or
 * the answer did not say whose it is.
 */
export type Presence = "here" | "asking" | "unreached" | "gone";

/**
 * What the query key of every ask starts with.
 */
const askKey = "who is signed in";
/**
 * The time between two asks while amplop can't be reached.
 */
const askAgainMs = 2_000;
/**
 * The longest time between two asks, whatever Retry-After says, so the page
 * is back within a minute of amplop.
 */
const askAtMostMs = 60_000;

let presence: Presence = "here";
/**
 * The email of the member whose data this tab holds, from its last session
 * read; undefined once that data is cleared.
 */
let member: string | undefined;
/**
 * Counts the asks, so only the latest one's answer counts.
 */
let asks = 0;
/**
 * What usePresence's component listens with.
 */
const listeners = new Set<() => void>();
/**
 * Stops the router watchOtherTabs watches now.
 */
let stopWatching: (() => void) | undefined;

void onAccountDataClear(() => {
  member = undefined;
  // The page the ask was about is going, e.g. by the session-end rule.
  asks += 1;
  if (covered()) setPresence("here");
});

/**
 * covered reports whether the page is covered: whose session it is, is not
 * known yet.
 */
function covered(): boolean {
  return presence === "asking" || presence === "unreached";
}

/**
 * setPresence sets presence to value, telling usePresence's component.
 */
function setPresence(value: Presence): void {
  presence = value;
  for (const listener of listeners) listener();
}

/**
 * watchOtherTabs keeps a signed-in page its own member's, whatever this
 * browser's other tabs do to the session they share. Two things reach it:
 *
 * - Another tab's news. Once the member signed out there, this tab starts
 *   over (startOver). After anything else, e.g. a sign-in, it covers its
 *   page and asks the server who is signed in: the same member gets the
 *   page back with what they typed, and nobody is the session-end rule's
 *   (watchSessionEnd), which hears the 401. While amplop can't be reached
 *   it asks again, still covered.
 * - Any session read of its own. One that names another member starts the
 *   tab over, also when the news never came.
 *
 * A page anyone may open, e.g. /verify-email, stays with what it reads
 * itself. What else the tab holds of the first member goes once they sign
 * out there, sign-in's way back to their page included, or once a session
 * read names another member.
 *
 * Only the latest call's router is watched, as watchSessionEnd's.
 */
export function watchOtherTabs(client: QueryClient, router: AnyRouter): void {
  // The build draws the app's shell in Node, where listening to the other
  // tabs would keep the build from ever exiting (otherTabs).
  if (typeof window === "undefined") return;
  stopWatching?.();
  setPresence("here");
  // A signed-in page on screen, or on its way there.
  const signedIn = () =>
    showsSignedIn(router) || needsSession(router, router.latestLocation.pathname);

  const session = hashKey(getGetCurrentSessionQueryKey());
  const stopReads = client.getQueryCache().subscribe((event) => {
    if (event.query.queryHash !== session) return;
    const read = client.getQueryData<ResponseCurrentSession>(getGetCurrentSessionQueryKey());
    if (!read) return;
    if (member !== undefined && member !== read.data.email) {
      if (signedIn()) {
        startOver(client);
        return;
      }
      // A page anyone may open stays. What the tab still holds from the
      // signed-in pages is the first member's.
      clearTabAccountData(client, "page-stays");
    }
    member = read.data.email;
  });

  const stopNews = onAccountDataClearedElsewhere(async (news) => {
    // Gone is final: the start page is opening.
    if (presence === "gone") return;
    if (!signedIn()) {
      // A page anyone may open, e.g. /verify-email, stays, and reads the
      // session again if it shows it. What the tab holds from the signed-in
      // pages goes with a sign-out; after anything else the next session
      // read says whose it is.
      const read = { queryKey: getGetCurrentSessionQueryKey(), exact: true };
      if (news !== "signed-out") {
        // Marked, not emptied: a read on its way, e.g. sign-in's guard's, goes
        // on, and the page keeps what it says until the answer.
        void client.invalidateQueries(read);
        return;
      }
      clearTabAccountData(client, "page-stays");
      void client.resetQueries(read);
      // Sign-in, on screen or opening, may lead back to the page the member
      // was on, from a 401 that came first: whoever signs in next would land
      // there.
      const { pathname, search } = router.latestLocation;
      if (pathname === "/sign-in" && "redirect" in search)
        void router.navigate({ to: "/sign-in", replace: true });
      return;
    }
    if (news === "signed-out") {
      startOver(client);
      return;
    }
    asks += 1;
    const ask = asks;
    // An older ask still unanswered would go on beside this one.
    void client.cancelQueries({ queryKey: [askKey] });
    setPresence("asking");
    let now: ResponseCurrentSession | undefined;
    let ended = false;
    try {
      // A read of its own: one already running may have left before the
      // session changed.
      now = await client.query<ResponseCurrentSession, ApiError>({
        queryKey: [askKey, ask],
        queryFn: () => getCurrentSession(),
        // Offline too, so the page says that amplop can't be reached.
        networkMode: "always",
        retry: (_, err) => {
          if (!unanswered(err)) return false;
          setPresence("unreached");
          return true;
        },
        retryDelay: (_, err) =>
          Math.min(askAtMostMs, Math.max(askAgainMs, retryAfterDelay(err.retryAfter) ?? 0)),
      });
    } catch (err) {
      ended = isSessionEnded(err);
    }
    if (ask !== asks) return;
    if (!now && !ended) {
      startOver(client);
      return;
    }
    // The listener on session reads hears of another member here, and starts
    // over.
    if (now) client.setQueryData(getGetCurrentSessionQueryKey(), now);
    if (!covered()) return;
    setPresence("here");
    if (!now) return;
    endKeptSignedOut();
    await rereadSession(client);
    // The guards and loaders run again only for a session that differs from
    // the one they gave the page, e.g. in its rights, or for a page that
    // failed to load: a loader that fails takes the page away, and what was
    // typed there. Not compared with the cache, which a read of the page's
    // own may have changed already.
    const { matches } = router.state;
    const context = matches.at(-1)?.context;
    const given = context && "session" in context ? context.session : undefined;
    const failed = matches.some((match) => match.status === "error");
    if (failed || hashKey([given]) !== hashKey([now.data])) await router.invalidate();
  });

  stopWatching = () => {
    asks += 1;
    stopReads();
    stopNews();
  };
}

/**
 * unanswered reports whether err leaves open who is signed in: anything but
 * a 401 or a complete answer of the wrong shape, e.g. one to a tab older
 * than the server, which a new document cures.
 */
function unanswered(err: ApiError): boolean {
  return err.kind !== "response" && !isSessionEnded(err);
}

/**
 * startOver clears what this tab holds for its member and has the root
 * take every page off the screen, then open the start page as a new
 * document, whose guard reads whose session the browser holds.
 *
 * DESIGN: the pages go first. Clearing empties the caches, not what a page
 * keeps itself, e.g. backup codes not saved yet, and a page still there
 * would have the browser ask before it leaves, where staying left them on
 * screen for the next member.
 *
 * The start page, not the address the tab has: an address can hold what the
 * member did, e.g. a search's words, and sign-in would open it for whoever
 * signs in there.
 */
function startOver(client: QueryClient): void {
  setPresence("gone");
  clearTabAccountData(client);
}

/**
 * subscribe adds listener to what setPresence tells, for
 * useSyncExternalStore, and returns the function that removes it.
 */
function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/**
 * usePresence returns what the tab knows of its pages' member, for the
 * root, which covers the page until it knows and drops it once gone.
 */
export function usePresence(): Presence {
  return useSyncExternalStore(
    subscribe,
    () => presence,
    // For the shell, which the build draws in Node.
    () => "here",
  );
}
