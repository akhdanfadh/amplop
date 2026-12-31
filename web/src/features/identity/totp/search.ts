import { trimPathRight } from "@tanstack/react-router";
import * as z from "zod";
import { sitePath } from "@/features/identity/auth/search";

/**
 * offerSearch reads the address of the two-factor offer: redirect is where
 * its answers lead, the page the sign-in was for. Anything but a path on this
 * site is dropped, as signInSearch does.
 */
export const offerSearch = z.object({
  redirect: sitePath.transform(pastOffer).optional().catch(undefined),
});

/**
 * pastOffer returns path, or, where path is the offer itself, what that one
 * leads to: a session that ends on the offer makes the offer the page its next
 * sign-in is for, and "Not now" must not open the offer again.
 */
function pastOffer(path: string): string | undefined {
  const { pathname, searchParams } = new URL(path, location.origin);
  // As the router matches it: any case, with or without a last slash.
  if (trimPathRight(pathname).toLowerCase() !== "/two-factor-setup") return path;
  return offerSearch.parse(Object.fromEntries(searchParams)).redirect;
}
