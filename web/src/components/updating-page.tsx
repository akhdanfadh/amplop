import type { ReactElement } from "react";
import type { ShownReadiness } from "@/api/updating";
import { SignedOutLayout } from "@/components/signed-out-layout";
import { SignedOutPage } from "@/components/signed-out-page";

/**
 * What the page says at each stage, each a whole message.
 */
const words: Record<ShownReadiness, { title: string; lead: string }> = {
  shown: {
    title: "amplop is starting or updating",
    lead: "Keep this tab open, and amplop loads once it's ready.",
  },
  long: {
    title: "amplop is taking longer than usual",
    lead:
      "It's still starting or updating. Ask your administrator to check amplop's log. " +
      "Keep this tab open, and amplop loads once it's ready.",
  },
  silent: {
    title: "amplop isn't answering",
    lead:
      "Ask your administrator to check amplop's log. " +
      "Keep this tab open, and amplop loads once it's ready.",
  },
};

/**
 * UpdatingPage replaces a page that waits for amplop to finish updating,
 * where no banner says so: a signed-out page's card, on a surface of its own,
 * with the words of stage.
 */
export function UpdatingPage({ stage }: { stage: ShownReadiness }): ReactElement {
  const { title, lead } = words[stage];
  return (
    <SignedOutLayout logoLinks={false}>
      {/* React puts it in the head, and takes it out with the page.
          NOTE: under the root's cover the page's own title stays in the head,
          and the tab shows the first
          (https://html.spec.whatwg.org/multipage/dom.html#document.title).
          React puts a new title before those there (from its source,
          react-dom's mountHoistable, not documented). "names the tab, over the
          title of the page it stands in front of" in
          updating-page.browser.test.tsx fails if that changes.
          https://github.com/akhdanfadh/amplop/issues/246 is to draw the app's
          title in one place. */}
      <title>{`${title} - amplop`}</title>
      {/* A new stage is a new message, whose title takes focus. */}
      <SignedOutPage title={title} lead={lead} step={stage} />
    </SignedOutLayout>
  );
}
