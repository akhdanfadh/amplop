import type { ReactElement, ReactNode } from "react";
import { cn } from "@/lib/cn";
import { StateRegion } from "@/components/route-states";
import { useLayout } from "@/hooks/use-layout";

/**
 * What takes the keyboard where a page's list can't: a title in the list, e.g.
 * that a search found nothing, or the reading pane's, of what is open or of a
 * state in its place (StatePage), whose title is an h1 on a phone. So an h2 with
 * a tabIndex anywhere in a mail page is a home of that page: give one to a title
 * only.
 */
export const paneTitles = "h2[tabindex], [data-slot=reading-pane] h1[tabindex]";

/**
 * MailPanes shows list beside reader, the conversation list and the
 * reading pane. The list is 26% of the window, from 300 px to 440 px, so
 * the reading pane keeps at least 480 px down to 780 px, where one pane
 * shows at a time: pane names which.
 *
 * DESIGN: no divider to drag: the fluid width covers what a member would
 * drag for, and a divider needs a way to resize without dragging
 * (WCAG 2.5.7), a handle visible at rest, and its width in pixels.
 */
export function MailPanes({
  list,
  reader,
  pane,
}: {
  list: ReactNode;
  reader: ReactNode;
  pane: "list" | "reader";
}): ReactElement {
  const layout = useLayout();
  const phone = layout === "phone";

  // One tree at every width, so a resize keeps the list, and focus in it,
  // where it is; on a phone the list hides while the reader shows.
  return (
    <div className="flex min-h-0 flex-1">
      <div
        className={cn(
          "overflow-auto",
          phone ? "min-w-0 flex-1" : "w-[clamp(300px,26vw,440px)] shrink-0 border-r",
          phone && pane === "reader" && "hidden",
        )}
      >
        {list}
      </div>
      {(!phone || pane === "reader") && (
        <div data-slot="reading-pane" className="min-w-0 flex-1 overflow-auto">
          {/* A state here, e.g. a conversation not found, sits in the page
              whose main the list holds; on a phone the reader is the page. */}
          <StateRegion value={phone ? "page" : "pane"}>{reader}</StateRegion>
        </div>
      )}
    </div>
  );
}
