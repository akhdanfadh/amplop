import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import { cn } from "@/lib/cn";
import { Address } from "@/components/address";
import { arriveAt, hasGoneOn, nothingHasFocus } from "@/lib/focus-home";
import { stepEnterClass } from "@/components/step-change";
import { Card, CardContent, CardDescription, CardHeader } from "@/components/ui/card";

/**
 * SignedOutPage is a signed-out page's content: a card with the page's
 * title, address on a line of its own when the page is about one, e.g.
 * "Check your email", a one-line lead, and children, the form or message,
 * then after, e.g. a link out of the flow, under the card. The title takes
 * focus when the page opens, and again when step changes, e.g. from the form
 * to its outcome, unless the member went on to another control meanwhile;
 * describedBy holds the ids of what it reads with it, parted by spaces, e.g.
 * of the notices above the form.
 */
export function SignedOutPage({
  title,
  address,
  lead,
  step,
  describedBy,
  after,
  children,
}: {
  title: string;
  address?: string;
  lead?: string;
  step?: string;
  describedBy?: string;
  after?: ReactNode;
  children?: ReactNode;
}): ReactElement {
  const titleRef = useRef<HTMLHeadingElement>(null);
  // Whether the step, and the title, have changed since the page opened:
  // new content fades in and rises 4 px (stepEnterClass); the first is
  // there at once. Set during render, React's way to keep what an earlier
  // render saw (react.dev, "Storing information from previous renders").
  const [first] = useState({ step, title });
  const [stepped, setStepped] = useState(false);
  const [retitled, setRetitled] = useState(false);
  if (!stepped && step !== first.step) setStepped(true);
  if (!retitled && title !== first.title) setRetitled(true);
  // The header is keyed by title and the content by step, so each enters
  // afresh when it changes. The header's entrance waits for a new title:
  // adding the class to a header that stays would start it anyway, e.g.
  // when a check finds the form under the same title.

  // A new page, or a new step on it, replaces what had focus, so a screen
  // reader starts from its title. A layout effect runs before the content's
  // own effects, so content may move focus on afterwards, e.g. to the field
  // of a form shown again. A later step leaves alone a member who went on
  // elsewhere while its answer was on its way, e.g. to "Not now" under the
  // two-factor offer.
  useLayoutEffect(() => {
    if (stepped && hasGoneOn()) return;
    arriveAt(titleRef.current);
  }, [step, stepped]);
  // Again once the content's own effects ran, if nothing has focus yet: a step
  // whose question led here, e.g. "Cancel setup?", keeps the page inert until
  // its dialog has gone, so the title could not take it before.
  useEffect(() => {
    if (nothingHasFocus()) arriveAt(titleRef.current);
  }, [step, stepped]);

  return (
    <main className="flex flex-col gap-6 wrap-anywhere">
      <Card className="gap-6 py-8 [--card-spacing:--spacing(6)]">
        <CardHeader
          // Keyed by title: a step that keeps its title, e.g. a check
          // that finds the form, keeps its header still.
          key={title}
          className={cn("justify-items-center text-center", retitled && stepEnterClass)}
        >
          <h1
            ref={titleRef}
            tabIndex={-1}
            className="text-2xl/8 font-semibold text-balance"
            aria-describedby={describedBy}
          >
            {title}
          </h1>
          {address && (
            <p className="font-medium">
              <Address email={address} />
            </p>
          )}
          {lead && <CardDescription className="text-balance">{lead}</CardDescription>}
        </CardHeader>
        {children && (
          <CardContent
            key={`${step}-content`}
            className={cn("flex flex-col gap-6", stepped && stepEnterClass)}
          >
            {children}
          </CardContent>
        )}
      </Card>
      {after}
    </main>
  );
}
