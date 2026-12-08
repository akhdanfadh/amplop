// Whether a message's replies go to another domain than its sender's
// (DESIGN.md "Reading pane"), which the message's header calls out.

import type { MailAddressOutput as Address } from "@/api/generated/model";

/**
 * repliesElsewhere reports whether replyTo sends replies to a domain none
 * of from's addresses is at. A Reply-To at the sender's own domain, e.g.
 * news@ answered at help@, is common and harmless, so only another domain
 * is worth calling out (amplop's choice).
 */
export function repliesElsewhere(replyTo: readonly Address[], from: readonly Address[]): boolean {
  const fromDomains = new Set(from.map(domain));
  return replyTo.some((entry) => entry.address !== "" && !fromDomains.has(domain(entry)));
}

/**
 * domain returns the part of entry's address after its last @, in lower
 * case: the domain, as an address's local part may itself hold an @ in
 * quotes (RFC 5321 section 4.1.2).
 */
function domain(entry: Address): string {
  return entry.address.slice(entry.address.lastIndexOf("@") + 1).toLowerCase();
}
