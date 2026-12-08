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
 * The channel to this browser's other amplop tabs, opened on first use.
 */
let channel: BroadcastChannel | undefined;

/**
 * otherTabs returns the channel that tells this browser's other amplop tabs
 * that one member's data ended here; undefined where the browser lacks
 * one, and other tabs then find out from their next 401, as before.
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
 * onAccountDataClearedElsewhere runs ended whenever another tab of this browser
 * clears its account data, e.g. as a member signs out or another signs
 * in there; it returns the function that stops it.
 */
export function onAccountDataClearedElsewhere(ended: () => void): () => void {
  const tabs = otherTabs();
  if (!tabs) return () => undefined;
  tabs.addEventListener("message", ended);
  return () => tabs.removeEventListener("message", ended);
}

/**
 * clearAccountData ends what the app holds for one member, as
 * clearTabAccountData does, and tells the browser's other amplop tabs.
 * Every sign-in, sign-out, and ended session calls it.
 */
export function clearAccountData(client: QueryClient): void {
  otherTabs()?.postMessage("ended");
  clearTabAccountData(client);
}

/**
 * clearTabAccountDataAndReload runs when another tab ended its member's
 * session: it clears what this tab holds for the member, as
 * clearTabAccountData does, then reload loads the page again, whose guard
 * reads whose session the browser holds.
 */
export function clearTabAccountDataAndReload(client: QueryClient, reload: () => void): void {
  // 1. Clear it first: a page holding typed text, e.g. a reply being
  // written, asks before the reload, and staying must keep nothing of the
  // member's.
  clearTabAccountData(client);
  reload();
}

/**
 * clearTabAccountData ends what this tab holds for one member, without
 * telling other tabs, e.g. when another tab ended it: it removes account
 * data and mutation variables, keeping the public setup status, runs what
 * onAccountDataClear registered, e.g. closing every toast and sending
 * Back to mail to the Inbox, and removes the values the browser kept for
 * the member (forgetMemberValues).
 */
export function clearTabAccountData(client: QueryClient): void {
  // 1. What else holds the member's data, e.g. the folds' collection,
  // which writes its storage key again as it empties.
  for (const clear of clearers) clear(client);

  // 2. Then the stored values, so no such write outlives them.
  forgetMemberValues();

  const setupHash = hashKey(getGetSetupStatusQueryKey());
  client.removeQueries({ predicate: (query) => query.queryHash !== setupHash });
  client.getMutationCache().clear();
}
