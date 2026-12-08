import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { noMessageOpen } from "@/features/mail/outgoing-messages/text";
import { EmptyPane } from "@/features/mail/messages/empty-pane";

/**
 * The Outbox's reading pane with no message open.
 */
export const Route = createFileRoute("/_app/_mail/mail/outbox/")({ component: NothingOpen });

function NothingOpen(): ReactElement {
  return <EmptyPane text={noMessageOpen} />;
}
