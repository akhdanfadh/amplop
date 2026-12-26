import type { ReactElement } from "react";
import { Link } from "@tanstack/react-router";
import { StatePage } from "@/components/route-states";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { messageGoneBody, messageGoneTitle } from "./text";

/**
 * MessageGone replaces a message the Outbox doesn't have: its account
 * disconnected, or an old link. Open Outbox leads on to the list.
 */
export function MessageGone(): ReactElement {
  return (
    <StatePage title={messageGoneTitle}>
      <p>{messageGoneBody}</p>
      <Link to="/mail/outbox" className={cn(buttonVariants({ variant: "outline" }), "w-fit")}>
        Open Outbox
      </Link>
    </StatePage>
  );
}
