import { Store, useSelector } from "@tanstack/react-store";
import { onAccountDataClear } from "@/api/account-data";
import { localStore, tabStore } from "@/lib/local-store";

/**
 * FoldKey names a sidebar item that folds: an account, by ID, or a parent
 * label, by its place.
 */
export type FoldKey = `account:${number}` | `label:${string}`;

// accountFold and labelFold return the fold key of an account and a label.

export function accountFold(id: number): FoldKey {
  return `account:${id}`;
}
export function labelFold(place: string): FoldKey {
  return `label:${place}`;
}

// The sessionStorage key of this tab's folds, and the localStorage key of
// the folds the member last chose in any tab. Each holds the unfolded keys as
// a JSON list.

const tabKey = "amplop-sidebar-folds";
const lastKey = "amplop-sidebar-last-folds";

/**
 * parse returns the keys text lists, leaving out what is no text, or undefined
 * when it holds no list, e.g. nothing yet, or what an older amplop left.
 */
function parse(text: string | null): string[] | undefined {
  try {
    const parsed: unknown = JSON.parse(text ?? "null");
    return Array.isArray(parsed)
      ? parsed.filter((key): key is string => typeof key === "string")
      : undefined;
  } catch {
    return undefined;
  }
}

/**
 * The sidebar items unfolded in this tab; everything else is folded. A key of
 * an account or label the member no longer has is never asked for, so it stays
 * harmlessly until the next sign-out.
 *
 * DESIGN: they are this tab's alone, not the browser's, so two tabs can show
 * two accounts' labels and a press in one never moves the other's sidebar. A
 * tab without folds of its own starts from those the member last chose in any
 * tab.
 */
const unfolded = new Store<ReadonlySet<string>>(
  new Set(parse(tabStore.getItem(tabKey)) ?? parse(localStore.getItem(lastKey))),
);

// Kept as this tab's own from the start, even none: a tab left without them
// would take another tab's later choice when it reloads.
keep(unfolded.state);

/**
 * keep makes keys this tab's unfolded items, also for its next load.
 */
function keep(keys: ReadonlySet<string>): void {
  unfolded.setState(() => keys);
  tabStore.setItem(tabKey, JSON.stringify([...keys]));
}

/**
 * useUnfolded returns the sidebar items the member unfolded.
 */
export function useUnfolded(): ReadonlySet<string> {
  return useSelector(unfolded);
}

/**
 * setUnfolded unfolds key when open is true, else folds it, as the member
 * chose, and keeps this tab's folds for a tab without folds of its own.
 */
export function setUnfolded(key: FoldKey, open: boolean): void {
  const keys = new Set(unfolded.state);
  if (open) keys.add(key);
  else keys.delete(key);
  keep(keys);
  localStore.setItem(lastKey, JSON.stringify([...keys]));
}

/**
 * unfold unfolds every key in keys, e.g. the path to the open place, and
 * leaves the rest as they are. It keeps nothing for other tabs, so moving
 * between places never changes where a tab without folds starts.
 */
export function unfold(keys: readonly FoldKey[]): void {
  keep(new Set([...unfolded.state, ...keys]));
}

// One member's folds end with their session, so the next member on this
// browser starts with everything folded: the session's end removes the
// stored keys, and this empties what the page holds in memory.
// The module lives as long as the page, so it never stops listening.
void onAccountDataClear(() => unfolded.setState(() => new Set()));
