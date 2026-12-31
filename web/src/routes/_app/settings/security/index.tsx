import { createFileRoute } from "@tanstack/react-router";
import { SecurityPage } from "@/features/identity/security/page";
import { readStatusOnce } from "@/features/identity/totp/show-status";

export const Route = createFileRoute("/_app/settings/security/")({
  // Read before the page draws: what the two-factor row says takes one line or
  // several, by the status and the role, so no placeholder could hold its room.
  // A failed read opens the page all the same, whose row tries again and says
  // so.
  //
  // DESIGN: a read that hangs holds the page until the request times out
  // (requestTimeoutMs), as it does on the other settings pages with a loader.
  // Reopened by a report of a slow Security.
  loader: async ({ context: { queryClient } }) => {
    await readStatusOnce(queryClient).catch(() => undefined);
  },
  component: SecurityPage,
  head: () => ({ meta: [{ title: "Security - amplop" }] }),
});
