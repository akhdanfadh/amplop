import { createFileRoute, redirect } from "@tanstack/react-router";

/**
 * /security is an entry address: messages already sent link it, so it stays
 * and opens Security wherever settings put it.
 */
export const Route = createFileRoute("/security")({
  beforeLoad: () => {
    throw redirect({ to: "/settings/security", replace: true });
  },
});
