import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { forgetLinkSecret, linkSecret, secretIn } from "@/lib/link-secret";

/**
 * useLinkSecret returns the secret of the emailed link that opened path, or
 * "" when the page opened without one. Only path's route calls it, and keys
 * its page by the secret, so that a link pasted into the tab later opens the
 * page afresh.
 */
export function useLinkSecret(path: string): string {
  const navigate = useNavigate();
  const pasted = useLocation({ select: (location) => secretIn(location.hash) });
  // getRouter took the opening link's secret out of the address at start; a
  // link pasted into this tab later changes only the hash, which wins.
  const [secret, setSecret] = useState(() => pasted || linkSecret(path));
  if (pasted && pasted !== secret) setSecret(pasted);

  // A later visit without a link must not reuse this one.
  useEffect(() => {
    forgetLinkSecret();
  }, []);

  // Replacing the entry keeps a pasted link's secret out of the address bar,
  // Back, and copied URLs.
  useEffect(() => {
    if (pasted) void navigate({ to: path, replace: true });
  }, [pasted, navigate, path]);

  return secret;
}
