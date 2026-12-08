import type { ReactElement } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { nothingOpen } from "@/features/mail/conversations/text";
import { EmptyPane } from "@/features/mail/messages/empty-pane";

/**
 * The reading pane with no conversation open.
 */
export const Route = createFileRoute("/_app/_mail/mail/$place/")({ component: NothingOpen });

function NothingOpen(): ReactElement {
  return <EmptyPane text={nothingOpen} />;
}
