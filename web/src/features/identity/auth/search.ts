import { linkOptions } from "@tanstack/react-router";
import * as z from "zod";

/**
 * isSitePath reports whether text is a path on this site: it starts with a
 * slash, and a browser that follows it stays here. The browser's own parser
 * says so: a second slash or a backslash starts another host, e.g.
 * `//evil.example`, also after a tab (https://url.spec.whatwg.org/#url-parsing).
 */
function isSitePath(text: string): boolean {
  if (!text.startsWith("/")) return false;
  try {
    return new URL(text, location.origin).origin === location.origin;
  } catch {
    // No address at all, e.g. `//[`.
    return false;
  }
}

/**
 * sitePath is an address to go on to after sign-in, a path on this site.
 */
export const sitePath = z.string().refine(isSitePath);

/**
 * signInSearch reads the sign-in page's address: redirect is where a
 * member who was sent to sign in goes back to afterwards. Anything but a
 * path on this site is dropped, so a crafted link can't send a member
 * elsewhere after they sign in. prompt is "login" where someone pressed a way
 * to sign in or finished a link: the form then opens also over a session.
 * Emails hold it too (noticeBody and ownBody on the server), so it stays. The
 * name and value are OpenID Connect's
 * (https://openid.net/specs/openid-connect-core-1_0.html#AuthRequest).
 */
export const signInSearch = z.object({
  redirect: sitePath.optional().catch(undefined),
  prompt: z.literal("login").optional().catch(undefined),
});

/**
 * signInAsked is where a link or a button that says "sign in" leads, and where
 * a finished link goes on: the form, also in a browser signed in to another
 * account. Only SignInAgain, on a page whose own session ended, the end of a
 * session, e.g. a Sign out, and a guard that finds none lead to plain
 * `/sign-in`.
 */
export const signInAsked = linkOptions({ to: "/sign-in", search: { prompt: "login" } });
