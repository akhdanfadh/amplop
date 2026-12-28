// The secret in an emailed link, kept in memory from app start until the
// route of the page the link opens reads it. Links put the secret after
// #secret=, in the fragment, which the browser never sends to a server.
//
// DESIGN: getRouter calls captureLinkSecret before anything renders or sends a
// request, so the secret leaves the address bar even when the setup gate's
// status request fails and the page never renders. Alternatives: the route's
// beforeLoad, after which the router reads the address again and the page
// loses the secret; a side effect when the route module loads, which hides
// the work in an import; and history state, which a browser may save to
// disk.

let kept: { path: string; secret: string } | undefined;

/**
 * secretIn returns the secret= value of fragment, an address's text after
 * #, or "" when it holds none.
 */
export function secretIn(fragment: string): string {
  return new URLSearchParams(fragment).get("secret") ?? "";
}

/**
 * captureLinkSecret keeps the secret= value of the address's fragment,
 * with the path it opened, and replaces the current history entry with the same
 * address without the fragment. An address whose fragment holds no secret,
 * and the build's prerender, which has no window, are left alone.
 *
 * DESIGN: a secret is found by its name, not by its page, so no page an
 * emailed link opens can be left out, and a fragment without one, e.g. a
 * link to a part of a page, keeps its meaning. It is kept with the
 * address's path as written, so a link whose path differs from the page's,
 * e.g. with a trailing slash, finds no secret: the server writes each path
 * exactly, and amplop serves from the root. The browser's history list
 * still holds the full link, as the email does: accepted while each link
 * works once and expires. Reopened if a link page acts on its secret
 * without a press.
 */
export function captureLinkSecret(): void {
  if (typeof window === "undefined") return;
  const { pathname, search, hash } = window.location;
  const secret = secretIn(hash.slice(1));
  if (!secret) return;

  kept = { path: pathname, secret };
  window.history.replaceState(window.history.state, "", pathname + search);
}

/**
 * linkSecret returns the secret captureLinkSecret kept for path, or "" if
 * none, so one page never reads another page's secret.
 */
export function linkSecret(path: string): string {
  return kept?.path === path ? kept.secret : "";
}

/**
 * forgetLinkSecret drops the kept secret, so a later visit to its page
 * without a link does not reuse it.
 */
export function forgetLinkSecret(): void {
  kept = undefined;
}
