import { hashKey, type QueryClient } from "@tanstack/react-query";
import { getGetSetupStatusQueryKey } from "@/api/generated/amplop";
import { forgetMemberValues } from "@/lib/local-store";

/**
 * What else holds a member's data, each cleared with the query cache.
 */
const clearers = new Set<(client: QueryClient) => void>();

/**
 * onAccountDataClear has clear run whenever clearAccountData does, with
 * its client, e.g. to drop mail's TanStack DB collections, and returns the
 * function that stops it. clear must not throw: the clearers run in turn,
 * and one that throws stops the rest, the stored values and the query
 * cache from being cleared.
 *
 * DESIGN: a module that holds a member's data registers itself, so this
 * module, which sign-in loads, never imports the mail pages' code.
 */
export function onAccountDataClear(clear: (client: QueryClient) => void): () => void {
  clearers.add(clear);
  return () => clearers.delete(clear);
}

/**
 * What a Sign out waits for.
 */
const waits = new Set<(client: QueryClient) => Promise<unknown>>();

/**
 * onBeforeSignOut has every Sign out wait for what wait returns for its client,
 * e.g. for mail's changes still to be sent, and returns the function that stops
 * it. The promise must settle and not reject; a Sign out that waits too long for
 * it asks the member, and goes without it unless they stay (useSignOut). That
 * question speaks of mail changes, so another part's wait needs words of its own.
 */
export function onBeforeSignOut(wait: (client: QueryClient) => Promise<unknown>): () => void {
  waits.add(wait);
  return () => waits.delete(wait);
}

/**
 * beforeSignOut returns once nothing is left that client's Sign out waits for
 * (onBeforeSignOut).
 */
export async function beforeSignOut(client: QueryClient): Promise<void> {
  await Promise.all([...waits].map((wait) => wait(client)));
}

/**
 * The channel to this browser's other amplop tabs, opened on first use.
 */
let channel: BroadcastChannel | undefined;

/**
 * otherTabs returns the channel that tells this browser's other amplop tabs
 * that one member's data ended here; undefined where the browser lacks
 * one, and other tabs then find out from their next read of the session.
 *
 * NOTE: opened on first use, never as the module loads: the build renders
 * the app's shell in Node, whose open BroadcastChannel would keep the
 * build from ever exiting.
 */
function otherTabs(): BroadcastChannel | undefined {
  if (!channel && typeof BroadcastChannel !== "undefined") {
    channel = new BroadcastChannel("amplop-account");
  }
  return channel;
}

/**
 * What a tab that cleared its member's data tells the others:
 * "signed-out", the member signed out there; "changed", anything else that
 * may have ended or replaced the browser's session, e.g. a sign-in.
 */
export type AccountNews = "signed-out" | "changed";

/**
 * onAccountDataClearedElsewhere runs heard with the news whenever another
 * tab of this browser clears its account data; it returns the function
 * that stops it.
 */
export function onAccountDataClearedElsewhere(heard: (news: AccountNews) => void): () => void {
  const tabs = otherTabs();
  if (!tabs) return () => undefined;
  const listener = (event: MessageEvent<AccountNews>) => heard(event.data);
  tabs.addEventListener("message", listener);
  return () => tabs.removeEventListener("message", listener);
}

/**
 * clearAccountData ends what the app holds for one member, as
 * clearTabAccountData does, and tells the browser's other amplop tabs the
 * news. Every sign-in, sign-out, and ended session calls it.
 */
export function clearAccountData(client: QueryClient, news: AccountNews = "changed"): void {
  otherTabs()?.postMessage(news);
  clearTabAccountData(client);
}

/**
 * What becomes of the page on screen as its tab's account data is cleared:
 * "page-goes", e.g. for sign-in; "page-stays", one that anyone may open.
 */
type PageAfterClear = "page-goes" | "page-stays";

/**
 * clearTabAccountData ends what this tab holds for one member, without
 * telling other tabs, e.g. when another tab ended it: it removes account
 * data and mutation variables, keeping the public setup status, runs what
 * onAccountDataClear registered, e.g. closing every toast and sending
 * Back to mail to the Inbox, and removes the values the browser kept for
 * the member (forgetMemberValues). A page that stays keeps the reads it
 * watches.
 */
export function clearTabAccountData(client: QueryClient, page: PageAfterClear = "page-goes"): void {
  // 1. What else holds the member's data, e.g. the folds' collection,
  // which writes its storage key again as it empties.
  for (const clear of clearers) clear(client);

  // 2. Then the stored values, so no such write outlives them.
  forgetMemberValues();

  // 3. The reads, after 1, which stops mail's collections from watching
  // theirs. On a page that stays, those still watched are its own, e.g.
  // whether registration is open: a removed read still on its way would leave
  // the page waiting for ever.
  const setup = hashKey(getGetSetupStatusQueryKey());
  client.removeQueries({
    type: page === "page-stays" ? "inactive" : "all",
    predicate: (query) => query.queryHash !== setup,
  });
  client.getMutationCache().clear();
}
